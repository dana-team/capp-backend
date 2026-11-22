package cluster

import (
	"context"
	"io"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
)

// PodLogs reads the end of one container's log. The controller-runtime
// client cannot: a pod log is a byte stream, not an object.
type PodLogs func(ctx context.Context, namespace, pod, container string, tailLines, limitBytes int64) (string, error)

// PodStream watches pods and follows container logs. Both are streams, which
// the controller-runtime client the handlers get does not offer.
type PodStream interface {
	// WatchPods watches the pods of namespace that match the label
	// selector. It starts with no resourceVersion, so the API server sends
	// an ADDED event for every pod that exists now before the changes.
	WatchPods(ctx context.Context, namespace, labelSelector string) (watch.Interface, error)
	// FollowLog follows one container's log from where start says, each
	// line prefixed with an RFC 3339 timestamp. The stream ends when the
	// container stops or ctx is done.
	FollowLog(ctx context.Context, namespace, pod, container string, start LogStart) (io.ReadCloser, error)
}

// LogStart says where a followed log begins: its last TailLines lines, or
// the lines from SinceTime on. Set one of them.
type LogStart struct {
	TailLines *int64
	// SinceTime goes to the API server with second precision, so the log
	// can start up to a second before it.
	SinceTime *time.Time
}

// PodLogsForSystem reads bounded pod logs through the backend client after
// policy middleware has authorized the request.
func PodLogsForSystem(clientset kubernetes.Interface) PodLogs {
	return func(ctx context.Context, namespace, pod, container string, tailLines, limitBytes int64) (string, error) {
		raw, err := clientset.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
			Container:  container,
			TailLines:  &tailLines,
			LimitBytes: &limitBytes,
		}).DoRaw(ctx)
		return string(raw), err
	}
}

// PodStreamForSystem provides streams through the backend client after policy
// middleware has authorized the request.
func PodStreamForSystem(clientset kubernetes.Interface) PodStream {
	return podStream{clientset: clientset}
}

type podStream struct{ clientset kubernetes.Interface }

func (p podStream) WatchPods(ctx context.Context, namespace, labelSelector string) (watch.Interface, error) {
	return p.clientset.CoreV1().Pods(namespace).Watch(ctx, metav1.ListOptions{LabelSelector: labelSelector})
}

func (p podStream) FollowLog(ctx context.Context, namespace, pod, container string, start LogStart) (io.ReadCloser, error) {
	opts := &corev1.PodLogOptions{
		Container:  container,
		Follow:     true,
		Timestamps: true,
		TailLines:  start.TailLines,
	}
	if start.SinceTime != nil {
		since := metav1.NewTime(*start.SinceTime)
		opts.SinceTime = &since
	}
	return p.clientset.CoreV1().Pods(namespace).GetLogs(pod, opts).Stream(ctx)
}
