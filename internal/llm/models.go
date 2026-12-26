package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// GetModels reads one page of an endpoint's model list into out. auth sets the headers. Errors
// are ErrListAuth, ErrListUnsupported or a plain failure, and name only the host.
func GetModels(ctx context.Context, hc *http.Client, url string, auth func(*http.Request), out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errors.New("listing models: the endpoint is not a URL")
	}
	auth(r)
	if hc == nil {
		hc = &http.Client{Transport: Transport}
	}
	resp, err := DoAPIRequest(hc, r)
	if err != nil {
		return fmt.Errorf("listing models: %w", transportError(r.URL.Host, err))
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return fmt.Errorf("%w (%s answered %d)", ErrListUnsupported, r.URL.Host, resp.StatusCode)
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w (%s answered %d)", ErrListAuth, r.URL.Host, resp.StatusCode)
	default:
		if e, _ := httpError(resp); e.Kind == ErrAuth {
			return fmt.Errorf("%w (%s answered %d)", ErrListAuth, r.URL.Host, resp.StatusCode)
		}
		return fmt.Errorf("listing models: %s answered %d", r.URL.Host, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out); err != nil {
		return fmt.Errorf("listing models: %w", err)
	}
	return nil
}
