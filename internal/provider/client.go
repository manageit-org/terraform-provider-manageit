package provider

import (
	"context"
	"io"
	"net/http"
	"time"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

// requestTimeout bounds one attempt of a request.
const requestTimeout = 60 * time.Second

func newClient(token, baseURL, userAgent string, poll, timeout time.Duration) (*manageit.Client, error) {
	return manageit.NewClient(token,
		manageit.WithBaseURL(baseURL),
		manageit.WithUserAgent(userAgent),
		manageit.WithPollInterval(poll),
		manageit.WithHTTPClient(&http.Client{Timeout: timeout, Transport: orders{next: http.DefaultTransport, timeout: timeout}}),
	)
}

// orders lets a request that orders something finish once it is on its way:
// cancelled by Ctrl-C or a timeout, it would still be carried out, and nobody
// would know what it made. Those are the requests with an Idempotency-Key.
//
// One attempt is detached, not the whole call: the client still stops waiting,
// retrying and queueing as soon as the context is cancelled, so nothing further
// is ordered.
type orders struct {
	next    http.RoundTripper
	timeout time.Duration
}

func (o orders) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || req.Header.Get("Idempotency-Key") == "" {
		return o.next.RoundTrip(req)
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), o.timeout)
	resp, err := o.next.RoundTrip(req.Clone(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelOnClose{resp.Body, cancel}
	return resp, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	defer c.cancel()
	return c.ReadCloser.Close()
}
