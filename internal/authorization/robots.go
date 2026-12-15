package authorization

import (
	"context"
	"crypto/subtle"
	"errors"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/robottoken"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
)

// Robot Secrets live in a target's policy namespace on the origin cluster, one
// per robot. The role is stored on the robot, not in the namespace policy, so
// create is a single write. Only sha256 of the token's secret part is stored.
const (
	RobotLabelValue             = "robot"
	RobotSecretPrefix           = "capp-robot-"
	RobotClusterAnnotation      = consts.CappAPIGroup + "/robot-cluster"
	RobotNamespaceAnnotation    = consts.CappAPIGroup + "/namespace"
	RobotNameAnnotation         = consts.CappAPIGroup + "/robot-name"
	RobotRoleAnnotation         = consts.CappAPIGroup + "/robot-role"
	RobotExpiresAtAnnotation    = consts.CappAPIGroup + "/robot-expires-at"
	RobotTTLDaysAnnotation      = consts.CappAPIGroup + "/robot-ttl-days"
	RobotCreatedByAnnotation    = consts.CappAPIGroup + "/robot-created-by"
	RobotDescriptionAnnotation  = consts.CappAPIGroup + "/robot-description"
	RobotTokenHashKey           = "tokenHash"
	robotNamespaceUIDAnnotation = NamespaceUIDAnnotation
)

// RobotStaleAfter is how long a policy namespace's robot watch may fail before
// its robots stop authenticating. Until then the cache answers, so a short API
// server hiccup does not fail CI; after it, a robot deleted (revoked) while the
// watch was down could still be cached, so its token gets 503 instead.
const RobotStaleAfter = 2 * time.Minute

// dummyRobotHash is compared against on an unknown ID, so a miss costs the same
// hash and comparison as a hit.
var dummyRobotHash = make([]byte, 32)

// Robot verification errors. Invalid and expired tokens share the response
// envelope of a bad user token.
var (
	ErrRobotInvalid = errors.New("robot token is invalid")
	ErrRobotExpired = errors.New("robot token has expired")
)

// Robot is a parsed robot Secret. It never holds the token or its hash.
type Robot struct {
	ID              string
	Cluster         string
	Namespace       string
	NamespaceUID    string
	Name            string
	Role            string
	CreatedBy       string
	Description     string
	CreatedAt       time.Time
	ExpiresAt       time.Time
	TTLDays         int
	SecretName      string
	ResourceVersion string
}

// Expired reports whether the robot's token no longer authenticates.
func (r Robot) Expired(now time.Time) bool { return !now.Before(r.ExpiresAt) }

// RobotSecretName is the name of the Secret that stores a robot.
func RobotSecretName(id string) string { return RobotSecretPrefix + id }

// RobotSelector selects robot Secrets; the informer is scoped by it so the
// backend never watches other Secrets.
func RobotSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{assignmentLabel: RobotLabelValue})
}

// ParseRobot reads a robot Secret. It returns false for anything that is not a
// consistent robot: wrong label, a name that does not match its ID, a role other
// than viewer or editor, or a missing hash or expiry.
func ParseRobot(secret *corev1.Secret) (Robot, []byte, bool) {
	if secret == nil || secret.Labels[assignmentLabel] != RobotLabelValue {
		return Robot{}, nil, false
	}
	a := secret.Annotations
	r := Robot{
		Cluster: a[RobotClusterAnnotation], Namespace: a[RobotNamespaceAnnotation], NamespaceUID: a[robotNamespaceUIDAnnotation],
		Name: a[RobotNameAnnotation], Role: a[RobotRoleAnnotation], CreatedBy: a[RobotCreatedByAnnotation],
		Description: a[RobotDescriptionAnnotation], CreatedAt: secret.CreationTimestamp.UTC(),
		SecretName: secret.Name, ResourceVersion: secret.ResourceVersion,
	}
	if r.Cluster == "" || r.Name == "" || r.NamespaceUID == "" || len(validation.ValidateNamespaceName(r.Namespace, false)) != 0 {
		return Robot{}, nil, false
	}
	if r.Role != RoleViewer && r.Role != RoleEditor {
		return Robot{}, nil, false
	}
	r.ID = robottoken.ID(r.Cluster, r.Namespace, r.Name)
	if secret.Name != RobotSecretName(r.ID) {
		return Robot{}, nil, false
	}
	expires, err := time.Parse(time.RFC3339, a[RobotExpiresAtAnnotation])
	if err != nil {
		return Robot{}, nil, false
	}
	r.ExpiresAt = expires.UTC()
	r.TTLDays, _ = strconv.Atoi(a[RobotTTLDaysAnnotation])
	hash := secret.Data[RobotTokenHashKey]
	if len(hash) != 32 {
		return Robot{}, nil, false
	}
	return r, hash, true
}

// RobotStore observes robot Secrets in every distinct policy namespace on the
// origin cluster. It is a sibling of the per-target Store: a robot watch problem
// never affects user traffic. Every replica runs its own store, so a token
// works on whichever replica gets the request, and a delete or rotate reaches
// all replicas through their watches.
type RobotStore struct {
	mu        sync.RWMutex
	clusters  map[string]string // cluster -> policy namespace
	informers map[string]cache.SharedIndexInformer
	synced    map[string]cache.InformerSynced
	degraded  map[string]time.Time // policy namespace -> failing since
	started   bool
	now       func() time.Time
}

// NewRobotStore prepares informers without making API calls. clusters maps each
// configured target to its policy namespace; targets may share one.
func NewRobotStore(policyClient kubernetes.Interface, clusters map[string]string) (*RobotStore, error) {
	if policyClient == nil || len(clusters) == 0 {
		return nil, errors.New("robot observation requires a client and at least one target")
	}
	s := &RobotStore{
		clusters: make(map[string]string, len(clusters)), informers: make(map[string]cache.SharedIndexInformer),
		synced: make(map[string]cache.InformerSynced), degraded: make(map[string]time.Time), now: time.Now,
	}
	for cluster, namespace := range clusters {
		if cluster == "" || len(validation.ValidateNamespaceName(namespace, false)) != 0 {
			return nil, errors.New("robot observation requires valid policy namespaces")
		}
		s.clusters[cluster] = namespace
		if _, exists := s.informers[namespace]; exists {
			continue
		}
		selector := RobotSelector().String()
		lw := &cache.ListWatch{
			ListWithContextFunc: func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
				opts.LabelSelector = selector
				result, err := policyClient.CoreV1().Secrets(namespace).List(ctx, opts)
				s.setDegraded(namespace, err != nil)
				return result, err
			},
			WatchFuncWithContext: func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
				opts.LabelSelector = selector
				result, err := policyClient.CoreV1().Secrets(namespace).Watch(ctx, opts)
				s.setDegraded(namespace, err != nil)
				return result, err
			},
		}
		informer := cache.NewSharedIndexInformer(cache.ToListWatcherWithWatchListSemantics(lw, policyClient), &corev1.Secret{}, 0, cache.Indexers{})
		if err := informer.SetTransform(cache.TransformFunc(func(obj any) (any, error) {
			if secret, ok := obj.(*corev1.Secret); ok {
				secret.ManagedFields = nil
			}
			return obj, nil
		})); err != nil {
			return nil, err
		}
		if err := informer.SetWatchErrorHandlerWithContext(func(ctx context.Context, _ *cache.Reflector, err error) {
			s.setDegraded(namespace, true)
			klog.FromContext(ctx).Error(nil, "robot observation failed", "namespace", namespace, "reason", authorizationErrorReason(err))
		}); err != nil {
			return nil, err
		}
		s.informers[namespace] = informer
		s.synced[namespace] = informer.HasSynced
	}
	return s, nil
}

// Run starts all informers, waits for cancellation, and joins them. Single-use.
func (s *RobotStore) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return errors.New("robot observation already started")
	}
	s.started = true
	s.mu.Unlock()
	var workers sync.WaitGroup
	for _, informer := range s.informers {
		workers.Go(func() { informer.RunWithContext(ctx) })
	}
	<-ctx.Done()
	workers.Wait()
	return nil
}

// Health reports, per cluster, whether its robot collection has synchronized,
// and which policy namespaces are degraded.
func (s *RobotStore) Health() (synced map[string]bool, degraded []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	synced = make(map[string]bool, len(s.clusters))
	for cluster, namespace := range s.clusters {
		synced[cluster] = s.synced[namespace]()
	}
	for namespace := range s.degraded {
		degraded = append(degraded, namespace)
	}
	sort.Strings(degraded)
	return synced, degraded
}

func (s *RobotStore) setDegraded(namespace string, degraded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !degraded {
		delete(s.degraded, namespace)
	} else if _, ok := s.degraded[namespace]; !ok {
		s.degraded[namespace] = s.now()
	}
}

// stale reports whether a policy namespace's watch has failed for longer than
// RobotStaleAfter.
func (s *RobotStore) stale(namespace string) bool {
	s.mu.RLock()
	since, ok := s.degraded[namespace]
	s.mu.RUnlock()
	return ok && s.now().Sub(since) > RobotStaleAfter
}

// Synced reports whether every robot collection has synchronized once. It stays
// true after that, also while a watch fails.
func (s *RobotStore) Synced() bool { return s.allSynced() }

func (s *RobotStore) allSynced() bool {
	for _, synced := range s.synced {
		if !synced() {
			return false
		}
	}
	return true
}

// Verify checks a robot token against the observed Secrets. Before every robot
// collection has synchronized it returns ErrUnavailable even for an unknown ID,
// so a CI job during a rollout retries instead of failing on "invalid token".
// It also returns ErrUnavailable for a robot whose policy namespace's watch has
// failed for longer than RobotStaleAfter, because the cache may still hold a
// robot that was deleted meanwhile.
//
// An unknown ID is hashed and compared like a known one, but a known ID still
// parses its Secret first, so response time is not guaranteed to hide whether a
// robot exists. That is acceptable: the ID derives from cluster, namespace and
// name, which are not secret, and the token's 256-bit secret is what protects it.
func (s *RobotStore) Verify(token string) (Robot, error) {
	id, secret, ok := robottoken.Parse(token)
	if !ok {
		return Robot{}, ErrRobotInvalid
	}
	if !s.allSynced() {
		return Robot{}, ErrUnavailable
	}
	robot, hash, namespace, found := s.lookup(id)
	if !found {
		hash = dummyRobotHash
	}
	if subtle.ConstantTimeCompare(robottoken.Hash(secret), hash) != 1 || !found {
		return Robot{}, ErrRobotInvalid
	}
	if s.stale(namespace) {
		return Robot{}, ErrUnavailable
	}
	if robot.Expired(s.now()) {
		return Robot{}, ErrRobotExpired
	}
	return robot, nil
}

// lookup finds a robot by ID and returns the policy namespace it was found in.
// The Secret must sit in the policy namespace of the cluster it names, and that
// cluster must be a configured target.
func (s *RobotStore) lookup(id string) (Robot, []byte, string, bool) {
	name := RobotSecretName(id)
	for namespace, informer := range s.informers {
		obj, exists, err := informer.GetIndexer().GetByKey(namespace + "/" + name)
		if err != nil || !exists {
			continue
		}
		secret, _ := obj.(*corev1.Secret)
		robot, hash, ok := ParseRobot(secret)
		if !ok || robot.ID != id || s.clusters[robot.Cluster] != namespace {
			continue
		}
		return robot, hash, namespace, true
	}
	return Robot{}, nil, "", false
}

// List returns the observed robots of one namespace on one cluster, by name.
// The bool is false until that cluster's robot collection has synchronized.
func (s *RobotStore) List(cluster, namespace string) ([]Robot, bool) {
	policyNamespace, ok := s.clusters[cluster]
	if !ok || !s.synced[policyNamespace]() {
		return nil, false
	}
	var robots []Robot
	for _, obj := range s.informers[policyNamespace].GetIndexer().List() {
		secret, _ := obj.(*corev1.Secret)
		if secret == nil || secret.Namespace != policyNamespace {
			continue
		}
		robot, _, ok := ParseRobot(secret)
		if ok && robot.Cluster == cluster && robot.Namespace == namespace {
			robots = append(robots, robot)
		}
	}
	slices.SortFunc(robots, func(a, b Robot) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		}
		return 0
	})
	return robots, true
}

// RobotSecret builds the Secret that stores robot r in policyNamespace with the
// token hash. ID and SecretName are derived from the robot's cluster, namespace
// and name; CreatedAt and ResourceVersion come from the API server.
func RobotSecret(r Robot, policyNamespace string, hash []byte) *corev1.Secret {
	id := robottoken.ID(r.Cluster, r.Namespace, r.Name)
	annotations := map[string]string{
		RobotClusterAnnotation:      r.Cluster,
		RobotNamespaceAnnotation:    r.Namespace,
		robotNamespaceUIDAnnotation: r.NamespaceUID,
		RobotNameAnnotation:         r.Name,
		RobotRoleAnnotation:         r.Role,
		RobotExpiresAtAnnotation:    r.ExpiresAt.UTC().Format(time.RFC3339),
		RobotTTLDaysAnnotation:      strconv.Itoa(r.TTLDays),
		RobotCreatedByAnnotation:    r.CreatedBy,
	}
	if r.Description != "" {
		annotations[RobotDescriptionAnnotation] = r.Description
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: RobotSecretName(id), Namespace: policyNamespace,
			Labels:      map[string]string{assignmentLabel: RobotLabelValue},
			Annotations: annotations,
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{RobotTokenHashKey: hash},
	}
}
