package authorization_test

import (
	"context"
	"testing"
	"time"

	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/robottoken"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func testRobot(cluster, name string) authorization.Robot {
	const namespace = "team-a"
	return authorization.Robot{
		Cluster: cluster, Namespace: namespace, NamespaceUID: "namespace-uid", Name: name, Role: authorization.RoleEditor,
		CreatedBy: "alice", ExpiresAt: time.Now().Add(24 * time.Hour), TTLDays: 1,
	}
}

func robotSecret(t *testing.T, r authorization.Robot, policyNamespace string) (*corev1.Secret, string) {
	t.Helper()
	token, hash, err := robottoken.New(robottoken.ID(r.Cluster, r.Namespace, r.Name))
	require.NoError(t, err)
	return authorization.RobotSecret(r, policyNamespace, hash), token
}

func runRobotStore(t *testing.T, client *fake.Clientset, clusters map[string]string) *authorization.RobotStore {
	t.Helper()
	store, err := authorization.NewRobotStore(client, clusters)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- store.Run(ctx) }()
	t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
	require.Eventually(t, func() bool {
		synced, _ := store.Health()
		for _, ok := range synced {
			if !ok {
				return false
			}
		}
		return true
	}, 5*time.Second, time.Millisecond)
	return store
}

func TestParseRobot(t *testing.T) {
	r := testRobot("prod", "deployer")
	r.Description = "ci"
	secret, _ := robotSecret(t, r, "capp-system")
	got, hash, ok := authorization.ParseRobot(secret)
	require.True(t, ok)
	require.Len(t, hash, 32)
	require.Equal(t, robottoken.ID("prod", "team-a", "deployer"), got.ID)
	require.Equal(t, "editor", got.Role)
	require.Equal(t, "ci", got.Description)
	require.Equal(t, r.ExpiresAt.Truncate(time.Second).UTC(), got.ExpiresAt)

	for name, change := range map[string]func(*corev1.Secret){
		"no label":       func(s *corev1.Secret) { delete(s.Labels, "rcs.dana.io/authorization") },
		"policy label":   func(s *corev1.Secret) { s.Labels["rcs.dana.io/authorization"] = "backend-policy" },
		"renamed":        func(s *corev1.Secret) { s.Name = "capp-robot-other" },
		"other robot":    func(s *corev1.Secret) { s.Annotations[authorization.RobotNameAnnotation] = "other" },
		"operator role":  func(s *corev1.Secret) { s.Annotations[authorization.RobotRoleAnnotation] = "operator" },
		"no expiry":      func(s *corev1.Secret) { delete(s.Annotations, authorization.RobotExpiresAtAnnotation) },
		"no uid":         func(s *corev1.Secret) { delete(s.Annotations, authorization.NamespaceUIDAnnotation) },
		"no hash":        func(s *corev1.Secret) { delete(s.Data, authorization.RobotTokenHashKey) },
		"short hash":     func(s *corev1.Secret) { s.Data[authorization.RobotTokenHashKey] = []byte("x") },
		"bad namespace":  func(s *corev1.Secret) { s.Annotations[authorization.RobotNamespaceAnnotation] = "Not_A_Namespace" },
		"missing secret": nil,
	} {
		t.Run(name, func(t *testing.T) {
			if change == nil {
				_, _, ok := authorization.ParseRobot(nil)
				require.False(t, ok)
				return
			}
			bad := secret.DeepCopy()
			change(bad)
			_, _, ok := authorization.ParseRobot(bad)
			require.False(t, ok)
		})
	}
}

func TestRobotStoreVerify(t *testing.T) {
	valid, validToken := robotSecret(t, testRobot("prod", "deployer"), "capp-system")
	expiredRobot := testRobot("prod", "old")
	expiredRobot.ExpiresAt = time.Now().Add(-time.Minute)
	expired, expiredToken := robotSecret(t, expiredRobot, "capp-system")
	// A robot Secret in another target's policy namespace names the wrong cluster.
	misplaced, misplacedToken := robotSecret(t, testRobot("prod", "misplaced"), "staging-system")
	unknownCluster, unknownToken := robotSecret(t, testRobot("gone", "deployer"), "capp-system")
	client := fake.NewClientset(valid, expired, misplaced, unknownCluster)
	store := runRobotStore(t, client, map[string]string{"prod": "capp-system", "staging": "staging-system"})

	robot, err := store.Verify(validToken)
	require.NoError(t, err)
	require.Equal(t, "deployer", robot.Name)
	require.Equal(t, "prod", robot.Cluster)

	_, err = store.Verify(expiredToken)
	require.ErrorIs(t, err, authorization.ErrRobotExpired)
	for name, token := range map[string]string{
		"misplaced":       misplacedToken,
		"unknown cluster": unknownToken,
		"malformed":       "capp_rbt_nope",
	} {
		_, err := store.Verify(token)
		require.ErrorIs(t, err, authorization.ErrRobotInvalid, name)
	}
	// A token for a known ID with another secret fails the hash compare.
	id, _, _ := robottoken.Parse(validToken)
	forged, _, err := robottoken.New(id)
	require.NoError(t, err)
	_, err = store.Verify(forged)
	require.ErrorIs(t, err, authorization.ErrRobotInvalid)

	robots, synced := store.List("prod", "team-a")
	require.True(t, synced)
	require.Len(t, robots, 2, "misplaced and unknown-cluster robots are not listed")
	require.Equal(t, "deployer", robots[0].Name)
	require.Equal(t, "old", robots[1].Name)
	_, synced = store.List("unknown", "team-a")
	require.False(t, synced)

	t.Run("rotate and delete reach the cache", func(t *testing.T) {
		rotated := valid.DeepCopy()
		newToken, newHash, err := robottoken.New(id)
		require.NoError(t, err)
		rotated.Data[authorization.RobotTokenHashKey] = newHash
		_, err = client.CoreV1().Secrets("capp-system").Update(t.Context(), rotated, metav1.UpdateOptions{})
		require.NoError(t, err)
		require.Eventually(t, func() bool { _, err := store.Verify(validToken); return err != nil }, 5*time.Second, time.Millisecond)
		_, err = store.Verify(newToken)
		require.NoError(t, err)
		require.NoError(t, client.CoreV1().Secrets("capp-system").Delete(t.Context(), rotated.Name, metav1.DeleteOptions{}))
		require.Eventually(t, func() bool { _, err := store.Verify(newToken); return err != nil }, 5*time.Second, time.Millisecond)
		_, err = store.Verify(newToken)
		require.ErrorIs(t, err, authorization.ErrRobotInvalid)
	})
}

// A failing watch keeps answering from the cache for RobotStaleAfter, then the
// robots of that policy namespace get 503 until the watch recovers, because a
// robot deleted meanwhile could still be cached.
func TestRobotStoreStale(t *testing.T) {
	prod, prodToken := robotSecret(t, testRobot("prod", "deployer"), "capp-system")
	staging, stagingToken := robotSecret(t, testRobot("staging", "deployer"), "staging-system")
	store := runRobotStore(t, fake.NewClientset(prod, staging), map[string]string{"prod": "capp-system", "staging": "staging-system"})
	now := time.Now()
	store.SetRobotClock(func() time.Time { return now })

	store.MarkRobotDegraded("capp-system", true)
	_, err := store.Verify(prodToken)
	require.NoError(t, err, "a fresh failure still answers from the cache")

	now = now.Add(authorization.RobotStaleAfter + time.Second)
	store.MarkRobotDegraded("capp-system", true) // a repeated failure keeps the first time
	_, err = store.Verify(prodToken)
	require.ErrorIs(t, err, authorization.ErrUnavailable)
	_, err = store.Verify(stagingToken)
	require.NoError(t, err, "another policy namespace is not affected")
	_, degraded := store.Health()
	require.Equal(t, []string{"capp-system"}, degraded)

	store.MarkRobotDegraded("capp-system", false)
	_, err = store.Verify(prodToken)
	require.NoError(t, err)
}

func TestRobotStoreUnsynced(t *testing.T) {
	secret, token := robotSecret(t, testRobot("prod", "deployer"), "capp-system")
	store, err := authorization.NewRobotStore(fake.NewClientset(secret), map[string]string{"prod": "capp-system"})
	require.NoError(t, err)
	_, err = store.Verify(token)
	require.ErrorIs(t, err, authorization.ErrUnavailable, "a real token answers unavailable before sync")
	unknown, _, err := robottoken.New(robottoken.ID("prod", "team-a", "made-up"))
	require.NoError(t, err)
	_, err = store.Verify(unknown)
	require.ErrorIs(t, err, authorization.ErrUnavailable, "so does a made-up one")
	_, synced := store.List("prod", "team-a")
	require.False(t, synced)
}

func TestNewRobotStoreValidation(t *testing.T) {
	_, err := authorization.NewRobotStore(nil, map[string]string{"prod": "capp-system"})
	require.Error(t, err)
	_, err = authorization.NewRobotStore(fake.NewClientset(), nil)
	require.Error(t, err)
	_, err = authorization.NewRobotStore(fake.NewClientset(), map[string]string{"prod": "Bad"})
	require.Error(t, err)
}
