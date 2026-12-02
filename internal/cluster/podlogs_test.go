package cluster

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPodLogsIn(t *testing.T) {
	clientset := fake.NewClientset(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team-a"}})
	readLog := PodLogsIn(clientset, "team-a")

	text, err := readLog(t.Context(), "team-a", "web", "app", 10, 1024)
	require.NoError(t, err)
	require.NotEmpty(t, text)

	_, err = readLog(t.Context(), "team-b", "web", "app", 10, 1024)
	require.True(t, k8serrors.IsForbidden(err), "got %v", err)
}

func TestPodStreamIn(t *testing.T) {
	clientset := fake.NewClientset(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "team-a"}})
	stream := PodStreamIn(clientset, "team-a")

	w, err := stream.WatchPods(t.Context(), "team-a", "app=web")
	require.NoError(t, err)
	w.Stop()
	tail := int64(5)
	body, err := stream.FollowLog(t.Context(), "team-a", "web", "app", LogStart{TailLines: &tail})
	require.NoError(t, err)
	_, err = io.ReadAll(body)
	require.NoError(t, err)
	require.NoError(t, body.Close())

	_, err = stream.WatchPods(t.Context(), "team-b", "")
	require.True(t, k8serrors.IsForbidden(err), "got %v", err)
	_, err = stream.FollowLog(t.Context(), "team-b", "web", "app", LogStart{TailLines: &tail})
	require.True(t, k8serrors.IsForbidden(err), "got %v", err)
}
