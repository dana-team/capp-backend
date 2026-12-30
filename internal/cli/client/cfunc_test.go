package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
)

// deadlines records, for each request, how long the client was ready to wait.
type deadlines struct{ waits []time.Duration }

func (d *deadlines) RoundTrip(r *http.Request) (*http.Response, error) {
	deadline, ok := r.Context().Deadline()
	if ok {
		d.waits = append(d.waits, time.Until(deadline).Round(time.Second))
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestFunctionTimeouts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"timeoutSeconds":300}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "", false)
	transport := &deadlines{}
	c.httpClient.Transport = transport
	functions := NewFunctions(c, "c1", "ns1")
	ctx := context.Background()

	_, err := functions.Create(ctx, api.FunctionRequest{})
	require.NoError(t, err)
	_, err = functions.Update(ctx, "f", api.FunctionRequest{})
	require.NoError(t, err)
	_, err = functions.Invoke(ctx, "f", api.FunctionTestRequest{})
	require.NoError(t, err)
	_, err = functions.Get(ctx, "f")
	require.NoError(t, err)

	short := 30 * time.Second
	assert.Equal(t, []time.Duration{functionWriteTimeout, functionWriteTimeout, short, 6 * time.Minute, short}, transport.waits)
}

func TestFunctionLogsLargerThanFourMiB(t *testing.T) {
	line := strings.Repeat("x", 5<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"pods":[{"pod":"p","lines":["` + line + `"]}]}`))
	}))
	defer srv.Close()
	resp, err := NewFunctions(New(srv.URL, "", false), "c1", "ns1").Logs(context.Background(), "f", 0)
	require.NoError(t, err)
	assert.Len(t, resp.Pods[0].Lines[0], len(line))
}
