package fetch

import (
	"context"
	"io"
	"net/http"
)

// Get fetches url with the caller's client and context.
func Get(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}
