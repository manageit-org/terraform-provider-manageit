package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

// rawAPI makes the calls the shared client has no method for yet.
type rawAPI struct {
	baseURL   string
	userAgent string
	// A closure, so that printing the struct cannot reveal the token.
	token func() string
}

func newRawAPI(baseURL, token, userAgent string) rawAPI {
	return rawAPI{baseURL: baseURL, userAgent: userAgent, token: func() string { return token }}
}

// attachFloatingIPToPort puts an allocated floating IP on one of a server's
// ports, such as the one on a private network. The API refuses an address that
// is in use. The request is sent once: the caller retries refusals.
func (a rawAPI) attachFloatingIPToPort(ctx context.Context, projectID, serverID, floatingIPID, portID string) error {
	body, err := json.Marshal(map[string]string{"floating_ip": floatingIPID, "port": portID})
	if err != nil {
		return err
	}
	for _, segment := range []string{projectID, serverID} {
		if !validID(segment) {
			return fmt.Errorf("invalid ID %q", segment)
		}
	}
	path := "/projects/" + projectID + "/servers/" + serverID + "/floating-ips"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", a.userAgent)

	client := &http.Client{
		Timeout:       60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return &manageit.RequestError{Method: http.MethodPost, Path: path, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	var message struct {
		Message string              `json:"message"`
		Errors  map[string][]string `json:"errors"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(data, &message)
	seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return &manageit.APIError{StatusCode: resp.StatusCode, Message: message.Message, Errors: message.Errors,
		RetryAfter: time.Duration(seconds) * time.Second, Method: http.MethodPost, Path: path}
}

// validID reports whether an ID is safe to place in a path.
func validID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}
