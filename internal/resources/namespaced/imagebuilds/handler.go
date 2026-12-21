// Package imagebuilds exposes namespaced ImageBuild resources.
package imagebuilds

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/desiredstate"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/namespaced"
	"github.com/dana-team/capp-backend/internal/resources/tracking"
	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	"github.com/gin-gonic/gin"
	"github.com/google/go-containerregistry/pkg/name"
	corev1 "k8s.io/api/core/v1"
	apierrorsk8s "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	resource                 = "imagebuilds"
	apiGroup                 = consts.ImageBuildAPIGroup
	apiVersion               = consts.ImageBuildAPIVersion
	nameField                = "name"
	rebuildRequestAnnotation = consts.ImageBuildRebuildRequestAnnotation
)

var imageTagPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

var imageBuildGVK = schema.GroupVersionKind{Group: apiGroup, Version: apiVersion, Kind: consts.ImageBuildResourceKind}

// Handler implements the namespaced ImageBuild API.
type Handler struct {
	tracker    *tracking.Tracker
	clusterMgr cluster.ClusterManager
}

// New returns an ImageBuild handler.
func New() *Handler { return &Handler{} }

// WithTracker records ImageBuild intent and reports drift.
func (h *Handler) WithTracker(tracker *tracking.Tracker) *Handler {
	h.tracker = tracker
	return h
}

// WithClusterManager supplies the configured cluster boundary for explicit migration.
func (h *Handler) WithClusterManager(manager cluster.ClusterManager) *Handler {
	h.clusterMgr = manager
	return h
}

// Name returns the resource handler name.
func (h *Handler) Name() string { return "imagebuilds" }

// RegisterRoutes registers ImageBuild CRUD routes.
func (h *Handler) RegisterRoutes(rg *gin.RouterGroup) {
	group := rg.Group("/namespaces/:namespace/" + resource)
	group.GET("", h.list)
	group.POST("", h.create)
	group.GET("/:name", h.get)
	group.PUT("/:name", h.update)
	group.DELETE("/:name", h.delete)
	group.POST("/:name/rebuild", h.rebuild)
	group.POST("/:name/migrate", h.migrate)
	tracking.Actions{Tracker: h.tracker, Kind: desiredstate.KindImageBuild, New: func() client.Object { return newObject("", "") }, ValidateRevert: h.validateRevert}.Register(group)
}

// RegisterWebhookRoute registers the token-authenticated GitLab ingress route.
func (h *Handler) RegisterWebhookRoute(rg *gin.RouterGroup) {
	rg.POST("/namespaces/:namespace/"+resource+"/:name/git-webhook", h.gitWebhook)
}

func (h *Handler) gitWebhook(c *gin.Context) {
	value, exists := c.Get(string(middleware.K8sClientKey))
	baseClient, ok := value.(client.Client)
	if !exists || !ok || baseClient == nil {
		_ = c.Error(fmt.Errorf("webhook client unavailable"))
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	k8sClient := client.NewNamespacedClient(baseClient, c.Param("namespace"))
	object := newObject(c.Param("namespace"), c.Param("name"))
	if err := k8sClient.Get(c.Request.Context(), client.ObjectKeyFromObject(object), object); err != nil {
		_ = c.Error(fmt.Errorf("webhook imagebuild lookup: %w", err))
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	secretName, _, nameErr := unstructured.NestedString(object.Object, "spec", "onPush", "webhookSecretRef", "name")
	secretKey, _, keyErr := unstructured.NestedString(object.Object, "spec", "onPush", "webhookSecretRef", "key")
	if nameErr != nil || keyErr != nil || secretName == "" || secretKey == "" {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	var secret corev1.Secret
	if err := k8sClient.Get(c.Request.Context(), client.ObjectKey{Namespace: object.GetNamespace(), Name: secretName}, &secret); err != nil {
		_ = c.Error(fmt.Errorf("webhook secret lookup: %w", err))
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	token := string(secret.Data[secretKey])
	if token == "" || !secureTokenEqual(c.GetHeader("X-Gitlab-Token"), token) {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	var payload struct {
		Tag *string `json:"tag"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	decoder := json.NewDecoder(c.Request.Body)
	if err := decoder.Decode(&payload); err != nil || payload.Tag == nil || !imageTagPattern.MatchString(*payload.Tag) {
		apierrors.Respond(c, apierrors.NewBadRequest("tag must be a valid image tag"))
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		apierrors.Respond(c, apierrors.NewBadRequest("invalid request body"))
		return
	}
	h.writeRebuildRequestForObject(c, k8sClient, object, *payload.Tag)
}

func secureTokenEqual(got, want string) bool {
	return len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

type (
	request        = api.Request
	imageBuildSpec = api.Spec
	source         = api.Source
	gitSource      = api.GitSource
	buildFile      = api.BuildFile
	rebuild        = api.Rebuild
	output         = api.Output
	onPush         = api.OnPush
)

type response = api.Response

func (h *Handler) list(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	var list unstructured.UnstructuredList
	list.SetGroupVersionKind(imageBuildGVK.GroupVersion().WithKind(consts.ImageBuildResourceKind + "List"))
	if err := k8sClient.List(c.Request.Context(), &list, client.InNamespace(c.Param("namespace"))); err != nil {
		apierrors.Respond(c, err)
		return
	}
	items := make([]response, 0, len(list.Items))
	objects := make([]client.Object, len(list.Items))
	for i := range list.Items {
		item := toResponse(&list.Items[i])
		items = append(items, item)
		objects[i] = &list.Items[i]
	}
	drifts, missing := h.tracker.InspectList(c, desiredstate.KindImageBuild, c.Param("namespace"), objects)
	for i := range items {
		items[i].Drift = drifts[i]
	}
	c.JSON(http.StatusOK, api.ListResponse{Items: items, Total: len(items), Missing: missing})
}

func (h *Handler) get(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	object := newObject(c.Param("namespace"), c.Param("name"))
	if err := k8sClient.Get(c.Request.Context(), client.ObjectKeyFromObject(object), object); err != nil {
		if apierrorsk8s.IsNotFound(err) {
			err = apierrors.NewNotFound("ImageBuild", c.Param("name"))
		}
		h.tracker.RespondReadError(c, imageBuildRef(c, object.GetNamespace(), object.GetName()), nil, err)
		return
	}
	resp := toResponse(object)
	resp.Drift = h.tracker.Inspect(c, imageBuildRef(c, object.GetNamespace(), object.GetName()), object)
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) create(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	var req request
	if err := c.ShouldBindJSON(&req); err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest("invalid request body"))
		return
	}
	if req.Name == "" {
		apierrors.Respond(c, apierrors.NewBadRequest("name is required"))
		return
	}
	object, err := h.toObject(c, req, nil)
	if err != nil {
		apierrors.Respond(c, err)
		return
	}
	write := h.tracker.Begin(c, imageBuildRef(c, object.GetNamespace(), object.GetName()))
	if err := k8sClient.Create(c.Request.Context(), object); err != nil {
		apierrors.Respond(c, err)
		return
	}
	resp := toResponse(object)
	resp.Warnings = write.Save(c, k8sClient, object)
	c.JSON(http.StatusCreated, resp)
}

func (h *Handler) update(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	var req request
	if err := c.ShouldBindJSON(&req); err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest("invalid request body"))
		return
	}
	name := c.Param("name")
	if req.Name != "" && req.Name != name {
		apierrors.Respond(c, apierrors.NewBadRequest("name must match URL"))
		return
	}
	current := newObject(c.Param("namespace"), name)
	if err := k8sClient.Get(c.Request.Context(), client.ObjectKeyFromObject(current), current); err != nil {
		if apierrorsk8s.IsNotFound(err) {
			err = apierrors.NewNotFound("ImageBuild", name)
		}
		apierrors.Respond(c, err)
		return
	}
	write := h.tracker.Begin(c, imageBuildRef(c, current.GetNamespace(), current.GetName()))
	_, ok := write.ResolveDrift(c, current)
	if !ok {
		return
	}
	req.Name = name
	updated, err := h.toObject(c, req, current)
	if err != nil {
		apierrors.Respond(c, err)
		return
	}
	if err := k8sClient.Update(c.Request.Context(), updated); err != nil {
		apierrors.Respond(c, err)
		return
	}
	warnings := write.Save(c, k8sClient, updated)
	resp := toResponse(updated)
	resp.Warnings = warnings
	resp.Drift = h.tracker.Inspect(c, imageBuildRef(c, updated.GetNamespace(), updated.GetName()), updated)
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) delete(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	object := newObject(c.Param("namespace"), c.Param("name"))
	if err := k8sClient.Get(c.Request.Context(), client.ObjectKeyFromObject(object), object); err != nil {
		if apierrorsk8s.IsNotFound(err) {
			err = apierrors.NewNotFound("ImageBuild", c.Param("name"))
		}
		apierrors.Respond(c, err)
		return
	}
	if err := k8sClient.Delete(c.Request.Context(), object); err != nil {
		if apierrorsk8s.IsNotFound(err) {
			err = apierrors.NewNotFound("ImageBuild", c.Param("name"))
		}
		apierrors.Respond(c, err)
		return
	}
	warnings := h.tracker.Forget(c, imageBuildRef(c, object.GetNamespace(), object.GetName()), k8sClient, object)
	tracking.RespondDeleted(c, warnings)
}

func imageBuildRef(c *gin.Context, namespace, name string) desiredstate.Ref {
	return tracking.Ref(c, desiredstate.KindImageBuild, namespace, name)
}

func (h *Handler) rebuild(c *gin.Context) {
	var req struct {
		Tag string `json:"tag"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || !imageTagPattern.MatchString(req.Tag) {
		apierrors.Respond(c, apierrors.NewBadRequest("tag must be a valid image tag"))
		return
	}
	h.writeRebuildRequest(c, req.Tag)
}

func (h *Handler) writeRebuildRequest(c *gin.Context, tag string) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	object := newObject(c.Param("namespace"), c.Param("name"))
	if err := k8sClient.Get(c.Request.Context(), client.ObjectKeyFromObject(object), object); err != nil {
		if apierrorsk8s.IsNotFound(err) {
			err = apierrors.NewNotFound("ImageBuild", c.Param("name"))
		}
		apierrors.Respond(c, err)
		return
	}
	h.writeRebuildRequestForObject(c, k8sClient, object, tag)
}

func (h *Handler) writeRebuildRequestForObject(c *gin.Context, k8sClient client.Client, object *unstructured.Unstructured, tag string) {
	key := client.ObjectKeyFromObject(object)
	firstAttempt := true
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if !firstAttempt {
			object = newObject(key.Namespace, key.Name)
			if err := k8sClient.Get(c.Request.Context(), key, object); err != nil {
				if apierrorsk8s.IsNotFound(err) {
					return apierrors.NewNotFound("ImageBuild", key.Name)
				}
				return err
			}
		}
		firstAttempt = false
		annotations := object.GetAnnotations()
		if pending := annotations[rebuildRequestAnnotation]; pending != "" {
			if pending != tag {
				return apierrors.NewConflict("an ImageBuild rebuild request is already pending")
			}
			return nil
		}
		requests, found, err := unstructured.NestedSlice(object.Object, "status", "pendingRebuildRequests")
		if err == nil && found && len(requests) >= 100 {
			return apierrors.NewConflict("the ImageBuild rebuild queue is full; retry later")
		}
		if annotations == nil {
			annotations = make(map[string]string)
		}
		annotations[rebuildRequestAnnotation] = tag
		object.SetAnnotations(annotations)
		return k8sClient.Update(c.Request.Context(), object)
	})
	if err != nil {
		apierrors.Respond(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"tag": tag, "accepted": true})
}

func (h *Handler) toObject(c *gin.Context, req request, current *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	namespace := c.Param("namespace")
	targetImage, err := validate(req.Spec)
	if err != nil {
		return nil, apierrors.NewBadRequest(err.Error())
	}
	reader, err := h.repositoryReader(c, c.Param("cluster"))
	if err != nil {
		return nil, apierrors.NewInternal(err)
	}
	conflict, err := imageBuildRepositoryConflict(c.Request.Context(), reader, targetImage, namespace, req.Name)
	if err != nil {
		return nil, apierrors.NewInternal(err)
	}
	if conflict {
		return nil, apierrors.NewConflict("an ImageBuild already owns this output repository")
	}

	object := newObject(namespace, req.Name)
	if current != nil {
		object = current.DeepCopy()
	}
	spec := toSpec(req.Spec)
	if err := unstructured.SetNestedMap(object.Object, spec, "spec"); err != nil {
		return nil, apierrors.NewInternal(err)
	}
	return object, nil
}

func (h *Handler) validateRevert(c *gin.Context, object client.Object) error {
	build, ok := object.(*unstructured.Unstructured)
	if !ok {
		return apierrors.NewInternal(fmt.Errorf("unexpected ImageBuild object type %T", object))
	}
	image, found, err := unstructured.NestedString(build.Object, "spec", "output", "image")
	if err != nil || !found {
		return apierrors.NewInternal(fmt.Errorf("desired ImageBuild output image is invalid"))
	}
	wanted, err := imageRepository(image)
	if err != nil {
		return apierrors.NewInternal(err)
	}
	reader, err := h.repositoryReader(c, c.Param("cluster"))
	if err != nil {
		return apierrors.NewInternal(err)
	}
	conflict, err := imageBuildRepositoryConflict(c.Request.Context(), reader, wanted, build.GetNamespace(), build.GetName())
	if err != nil {
		return apierrors.NewInternal(err)
	}
	if conflict {
		return apierrors.NewConflict("an ImageBuild already owns this output repository")
	}
	return nil
}

func imageBuildRepositoryConflict(ctx context.Context, k8sClient client.Client, wanted, excludeNamespace, excludeName string) (bool, error) {
	var list unstructured.UnstructuredList
	list.SetGroupVersionKind(imageBuildGVK.GroupVersion().WithKind(consts.ImageBuildResourceKind + "List"))
	if err := k8sClient.List(ctx, &list); err != nil {
		return false, err
	}
	for i := range list.Items {
		item := &list.Items[i]
		if item.GetDeletionTimestamp() != nil || item.GetNamespace() == excludeNamespace && item.GetName() == excludeName {
			continue
		}
		image, found, err := unstructured.NestedString(item.Object, "spec", "output", "image")
		if err != nil {
			return false, apierrors.NewInternal(err)
		}
		if !found {
			continue
		}
		repository, err := imageRepository(image)
		if err == nil && repository == wanted {
			return true, nil
		}
	}
	return false, nil
}

func validate(spec imageBuildSpec) (string, error) {
	if spec.Source.Type != "Git" {
		return "", fmt.Errorf("source.type must be Git")
	}
	if strings.TrimSpace(spec.Source.Git.URL) == "" {
		return "", fmt.Errorf("source.git.url is required")
	}
	if strings.Contains(spec.Source.Git.URL, "://") {
		gitURL, err := url.Parse(spec.Source.Git.URL)
		if err != nil {
			return "", fmt.Errorf("source.git.url is invalid")
		}
		if gitURL.User != nil {
			_, hasPassword := gitURL.User.Password()
			if hasPassword || !strings.EqualFold(gitURL.Scheme, "ssh") {
				return "", fmt.Errorf("source.git.url must not contain credentials; use cloneSecret")
			}
		}
	}
	if spec.BuildFile.Mode != "Present" && spec.BuildFile.Mode != "Absent" {
		return "", fmt.Errorf("buildFile.mode must be Present or Absent")
	}
	targetImage, err := writableImageRepository(spec.Output.Image)
	if err != nil {
		return "", fmt.Errorf("output.image must be a valid image reference")
	}
	if spec.Rebuild != nil && spec.Rebuild.Mode != "OnPush" {
		return "", fmt.Errorf("rebuild.mode must be OnPush")
	}
	if (spec.Rebuild != nil) != (spec.OnPush != nil) {
		return "", fmt.Errorf("rebuild and onPush must be configured together")
	}
	if spec.OnPush != nil && (spec.OnPush.WebhookSecretName == "" || spec.OnPush.WebhookSecretKey == "") {
		return "", fmt.Errorf("onPush requires webhookSecretName and webhookSecretKey")
	}
	return targetImage, nil
}

func writableImageRepository(image string) (string, error) {
	parsed, err := name.NewRepository(image)
	if err != nil {
		return "", err
	}
	return parsed.Name(), nil
}

func imageRepository(image string) (string, error) {
	parsed, err := name.ParseReference(image)
	if err != nil {
		return "", err
	}
	return parsed.Context().Name(), nil
}

func toSpec(spec imageBuildSpec) map[string]any {
	git := map[string]any{"url": spec.Source.Git.URL}
	if spec.Source.Git.Revision != "" {
		git["revision"] = spec.Source.Git.Revision
	}
	if spec.Source.Git.CloneSecret != "" {
		git["cloneSecret"] = map[string]any{nameField: spec.Source.Git.CloneSecret}
	}
	output := map[string]any{"image": spec.Output.Image}
	if spec.Output.PushSecret != "" {
		output["pushSecret"] = map[string]any{nameField: spec.Output.PushSecret}
	}
	source := map[string]any{"type": spec.Source.Type, "git": git}
	if spec.Source.ContextDir != "" {
		source["contextDir"] = spec.Source.ContextDir
	}
	result := map[string]any{
		"source":    source,
		"buildFile": map[string]any{"mode": spec.BuildFile.Mode},
		"output":    output,
	}
	if spec.Rebuild != nil {
		result["rebuild"] = map[string]any{"mode": spec.Rebuild.Mode}
	}
	if spec.OnPush != nil {
		result["onPush"] = map[string]any{"webhookSecretRef": map[string]any{nameField: spec.OnPush.WebhookSecretName, "key": spec.OnPush.WebhookSecretKey}}
	}
	return result
}

func newObject(namespace, name string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{"apiVersion": apiGroup + "/" + apiVersion, "kind": "ImageBuild"}}
	object.SetNamespace(namespace)
	object.SetName(name)
	return object
}

func toResponse(object *unstructured.Unstructured) response {
	spec, _, _ := unstructured.NestedMap(object.Object, "spec")
	status, _, _ := unstructured.NestedMap(object.Object, "status")
	safeStatus := map[string]any{}
	for _, key := range []string{"buildRef", "lastBuildRunRef", "buildRunCounter", "latestImage"} {
		if value, found := status[key]; found {
			safeStatus[key] = value
		}
	}
	if conditions, ok := status["conditions"].([]any); ok {
		safeConditions := make([]any, 0, len(conditions))
		for _, condition := range conditions {
			fields, ok := condition.(map[string]any)
			if !ok {
				continue
			}
			safeCondition := map[string]any{}
			for _, key := range []string{"type", "status", "reason", "message", "lastTransitionTime", "observedGeneration"} {
				if value, found := fields[key]; found {
					safeCondition[key] = value
				}
			}
			safeConditions = append(safeConditions, safeCondition)
		}
		safeStatus["conditions"] = safeConditions
	}
	if onPush, ok := status["onPush"].(map[string]any); ok {
		safeStatus["onPush"] = safeOnPushStatus(onPush)
	}
	return response{Name: object.GetName(), Namespace: object.GetNamespace(), Spec: safeSpec(spec), Status: safeStatus}
}

func safeSpec(spec map[string]any) map[string]any {
	safe := map[string]any{}
	if source, ok := spec["source"].(map[string]any); ok {
		safe["source"] = safeSourceSpec(source)
	}
	if buildFile, ok := spec["buildFile"].(map[string]any); ok {
		safe["buildFile"] = filterMap(buildFile, "mode")
	}
	if rebuild, ok := spec["rebuild"].(map[string]any); ok {
		safe["rebuild"] = filterMap(rebuild, "mode")
	}
	if output, ok := spec["output"].(map[string]any); ok {
		safeOutput := filterMap(output, "image")
		if secret, ok := output["pushSecret"].(map[string]any); ok {
			if secretName, ok := secret[nameField]; ok {
				safeOutput["pushSecret"] = secretName
			}
		}
		safe["output"] = safeOutput
	}
	if onPush, ok := spec["onPush"].(map[string]any); ok {
		if secret, ok := onPush["webhookSecretRef"].(map[string]any); ok {
			safe["onPush"] = map[string]any{
				"webhookSecretName": secret[nameField],
				"webhookSecretKey":  secret["key"],
			}
		}
	}
	return safe
}

func safeSourceSpec(source map[string]any) map[string]any {
	safe := filterMap(source, "type", "contextDir")
	git, ok := source["git"].(map[string]any)
	if !ok {
		return safe
	}
	safeGit := filterMap(git, "url", "revision")
	if secret, ok := git["cloneSecret"].(map[string]any); ok {
		if secretName, ok := secret[nameField]; ok {
			safeGit["cloneSecret"] = secretName
		}
	}
	safe["git"] = safeGit
	return safe
}

func filterMap(input map[string]any, keys ...string) map[string]any {
	filtered := map[string]any{}
	for _, key := range keys {
		if value, found := input[key]; found {
			filtered[key] = value
		}
	}
	return filtered
}

func safeOnPushStatus(status map[string]any) map[string]any {
	safe := filterMap(status, "triggerCounter")
	if event, ok := status["lastReceived"].(map[string]any); ok {
		safe["lastReceived"] = safePushEvent(event)
	}
	if events, ok := status["pending"].([]any); ok {
		pending := make([]any, 0, len(events))
		for _, event := range events {
			if fields, ok := event.(map[string]any); ok {
				pending = append(pending, safePushEvent(fields))
			}
		}
		safe["pending"] = pending
	}
	if run, ok := status["lastTriggeredBuildRun"].(map[string]any); ok {
		safe["lastTriggeredBuildRun"] = filterMap(run, nameField, "commitSHA", "triggeredAt")
	}
	return safe
}

func safePushEvent(event map[string]any) map[string]any {
	return filterMap(event, "ref", "commitSHA", "receivedAt")
}
