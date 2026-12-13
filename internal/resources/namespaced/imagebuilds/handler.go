// Package imagebuilds exposes namespaced ImageBuild resources.
package imagebuilds

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/desiredstate"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/namespaced"
	"github.com/dana-team/capp-backend/internal/resources/tracking"
	"github.com/dana-team/capp-backend/pkg/api/common"
	"github.com/dana-team/capp-backend/pkg/api/drift"
	"github.com/gin-gonic/gin"
	"github.com/google/go-containerregistry/pkg/name"
	apierrorsk8s "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	resource                 = "imagebuilds"
	apiGroup                 = "build.dana.io"
	apiVersion               = "v1alpha1"
	rebuildRequestAnnotation = consts.ImageBuildRebuildRequestAnnotation
	nameField                = "name"
)

var imageBuildGVK = schema.GroupVersionKind{Group: apiGroup, Version: apiVersion, Kind: "ImageBuild"}

// Handler implements the namespaced ImageBuild API.
type Handler struct{ tracker *tracking.Tracker }

// New returns an ImageBuild handler.
func New() *Handler { return &Handler{} }

// NewList returns an ImageBuild list for namespace adoption.
func NewList() client.ObjectList {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(imageBuildGVK.GroupVersion().WithKind("ImageBuildList"))
	return list
}

// WithTracker enables desired-state backup, drift reporting, and rollback.
func (h *Handler) WithTracker(tracker *tracking.Tracker) *Handler { h.tracker = tracker; return h }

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
	tracking.Actions{Tracker: h.tracker, Kind: desiredstate.KindImageBuild, New: func() client.Object { return newObject("", "") }}.Register(group)
}

type request struct {
	Name string         `json:"name"`
	Spec imageBuildSpec `json:"spec"`
}

type imageBuildSpec struct {
	Source    source    `json:"source"`
	BuildFile buildFile `json:"buildFile"`
	Rebuild   *rebuild  `json:"rebuild,omitempty"`
	Output    output    `json:"output"`
	OnPush    *onPush   `json:"onPush,omitempty"`
}

type source struct {
	Type       string    `json:"type"`
	Git        gitSource `json:"git"`
	ContextDir string    `json:"contextDir,omitempty"`
}
type gitSource struct {
	URL         string `json:"url"`
	Revision    string `json:"revision,omitempty"`
	CloneSecret string `json:"cloneSecret,omitempty"`
}
type buildFile struct {
	Mode string `json:"mode"`
}
type rebuild struct {
	Mode string `json:"mode"`
}
type output struct {
	Image      string `json:"image"`
	PushSecret string `json:"pushSecret,omitempty"`
}
type onPush struct {
	WebhookSecretName string `json:"webhookSecretName"`
	WebhookSecretKey  string `json:"webhookSecretKey"`
}

type response struct {
	Name      string           `json:"name"`
	Namespace string           `json:"namespace"`
	Spec      map[string]any   `json:"spec"`
	Status    map[string]any   `json:"status,omitempty"`
	Drift     *drift.Drift     `json:"drift,omitempty"`
	Warnings  []common.Warning `json:"warnings,omitempty"`
}

func (h *Handler) list(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	var list unstructured.UnstructuredList
	list.SetGroupVersionKind(imageBuildGVK.GroupVersion().WithKind("ImageBuildList"))
	if err := k8sClient.List(c.Request.Context(), &list, client.InNamespace(c.Param("namespace"))); err != nil {
		apierrors.Respond(c, err)
		return
	}
	objects := make([]client.Object, 0, len(list.Items))
	for i := range list.Items {
		objects = append(objects, &list.Items[i])
	}
	drifts, missing := h.tracker.InspectList(c, desiredstate.KindImageBuild, c.Param("namespace"), objects)
	items := make([]response, 0, len(list.Items))
	for i := range list.Items {
		item := toResponse(&list.Items[i])
		item.Drift = drifts[i]
		items = append(items, item)
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "missing": missing})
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
		apierrors.Respond(c, err)
		return
	}
	resp := toResponse(object)
	resp.Drift = h.tracker.Inspect(c, imageBuildRef(c, object.GetName()), object)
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
	object, err := h.toObject(c, k8sClient, req, nil)
	if err != nil {
		apierrors.Respond(c, err)
		return
	}
	if err := k8sClient.Create(c.Request.Context(), object); err != nil {
		apierrors.Respond(c, err)
		return
	}
	resp := toResponse(object)
	resp.Warnings = h.tracker.Begin(c, imageBuildRef(c, req.Name)).Save(c, k8sClient, object)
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
	req.Name = name
	write := h.tracker.Begin(c, imageBuildRef(c, name))
	if _, ok := write.ResolveDrift(c, current); !ok {
		return
	}
	updated, err := h.toObject(c, k8sClient, req, current)
	if err != nil {
		apierrors.Respond(c, err)
		return
	}
	if err := k8sClient.Update(c.Request.Context(), updated); err != nil {
		apierrors.Respond(c, err)
		return
	}
	resp := toResponse(updated)
	resp.Warnings = write.Save(c, k8sClient, updated)
	c.JSON(http.StatusOK, resp)
}

func (h *Handler) delete(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	object := newObject(c.Param("namespace"), c.Param("name"))
	write := h.tracker.Begin(c, imageBuildRef(c, object.GetName()))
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
	if warnings := write.Delete(c, k8sClient, object); len(warnings) > 0 {
		c.JSON(http.StatusOK, gin.H{"warnings": warnings})
		return
	}
	c.Status(http.StatusNoContent)
}

func imageBuildRef(c *gin.Context, name string) desiredstate.Ref {
	return tracking.Ref(c, desiredstate.KindImageBuild, c.Param("namespace"), name)
}

func (h *Handler) rebuild(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	var req struct {
		Tag string `json:"tag,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		apierrors.Respond(c, apierrors.NewBadRequest("invalid rebuild request"))
		return
	}
	if req.Tag != "" && !validTag(req.Tag) {
		apierrors.Respond(c, apierrors.NewBadRequest("tag must be a valid image tag"))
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
	if _, err := validateOutputImage(object); err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest("ImageBuild has no valid default output tag"))
		return
	}
	annotations := object.GetAnnotations()
	if _, pending := annotations[rebuildRequestAnnotation]; pending {
		apierrors.Respond(c, apierrors.NewConflict("an ImageBuild rebuild request is already pending"))
		return
	}
	if annotations == nil {
		annotations = make(map[string]string)
	}
	annotations[rebuildRequestAnnotation] = req.Tag
	object.SetAnnotations(annotations)
	if err := k8sClient.Update(c.Request.Context(), object); err != nil {
		apierrors.Respond(c, err)
		return
	}
	c.JSON(http.StatusAccepted, toResponse(object))
}

func (h *Handler) toObject(c *gin.Context, k8sClient client.Client, req request, current *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	namespace := c.Param("namespace")
	targetImage, err := validate(req.Spec)
	if err != nil {
		return nil, apierrors.NewBadRequest(err.Error())
	}
	var list unstructured.UnstructuredList
	list.SetGroupVersionKind(imageBuildGVK.GroupVersion().WithKind("ImageBuildList"))
	if err := k8sClient.List(c.Request.Context(), &list); err != nil {
		return nil, err
	}
	for i := range list.Items {
		item := &list.Items[i]
		if (item.GetNamespace() == namespace && item.GetName() == req.Name) || item.GetDeletionTimestamp() != nil {
			continue
		}
		image, found, err := unstructured.NestedString(item.Object, "spec", "output", "image")
		if err != nil {
			return nil, apierrors.NewInternal(err)
		}
		if !found {
			continue
		}
		existingImage, err := imageRepository(image)
		if err == nil && existingImage == targetImage {
			return nil, apierrors.NewConflict("an ImageBuild already owns this output repository")
		}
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

func validate(spec imageBuildSpec) (string, error) {
	if spec.Source.Type != "Git" {
		return "", fmt.Errorf("source.type must be Git")
	}
	if strings.TrimSpace(spec.Source.Git.URL) == "" {
		return "", fmt.Errorf("source.git.url is required")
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
	parsed, err := name.ParseReference(image)
	if err != nil {
		return "", err
	}
	if _, ok := parsed.(name.Tag); !ok || !hasExplicitTag(image) {
		return "", fmt.Errorf("output image must include a valid default tag")
	}
	return parsed.Context().Name(), nil
}

func imageRepository(image string) (string, error) {
	parsed, err := name.ParseReference(image)
	if err != nil {
		return "", err
	}
	return parsed.Context().Name(), nil
}

func hasExplicitTag(image string) bool {
	separator := strings.LastIndex(image, "/")
	return strings.LastIndex(image, ":") > separator && !strings.Contains(image, "@")
}

func validTag(tag string) bool {
	if tag == "" {
		return false
	}
	_, err := name.NewTag("example.invalid/image:"+tag, name.StrictValidation)
	return err == nil
}

func validateOutputImage(object *unstructured.Unstructured) (string, error) {
	image, found, err := unstructured.NestedString(object.Object, "spec", "output", "image")
	if err != nil || !found {
		return "", fmt.Errorf("output image is missing")
	}
	return writableImageRepository(image)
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
	result := map[string]any{
		"source": map[string]any{
			"type":       spec.Source.Type,
			"git":        git,
			"contextDir": spec.Source.ContextDir,
		},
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
		safeSource := filterMap(source, "type", "contextDir")
		if git, ok := source["git"].(map[string]any); ok {
			safeGit := filterMap(git, "url", "revision")
			if secret, ok := git["cloneSecret"].(map[string]any); ok {
				safeGit["cloneSecret"] = filterMap(secret, nameField)
			}
			safeSource["git"] = safeGit
		}
		safe["source"] = safeSource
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
			safeOutput["pushSecret"] = filterMap(secret, nameField)
		}
		safe["output"] = safeOutput
	}
	if onPush, ok := spec["onPush"].(map[string]any); ok {
		if secret, ok := onPush["webhookSecretRef"].(map[string]any); ok {
			safe["onPush"] = map[string]any{"webhookSecretRef": filterMap(secret, nameField, "key")}
		}
	}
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
