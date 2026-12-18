package modelprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/llmhttp"
)

// ListUpstreamModels queries the upstream provider's /models endpoint for
// openai, openai-responses, anthropic, or gemini formats and returns sorted unique IDs.
func ListUpstreamModels(ctx context.Context, format, baseURL, apiKey, proxy string) ([]string, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, fmt.Errorf("api_key is required")
	}

	client, err := llmhttp.NewClient(proxy)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy: %w", err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var endpoint string
	switch format {
	case "openai", "openai-responses":
		if baseURL == "" {
			baseURL = "https://api.openai.com/v1"
		}
		endpoint = baseURL + "/models"
	case "anthropic":
		if baseURL == "" {
			baseURL = "https://api.anthropic.com/v1"
		}
		if strings.HasSuffix(baseURL, "/v1") {
			endpoint = baseURL + "/models"
		} else {
			endpoint = baseURL + "/v1/models"
		}
	case "gemini":
		if baseURL == "" {
			baseURL = "https://generativelanguage.googleapis.com"
		}
		if strings.Contains(baseURL, "/v1beta") {
			endpoint = baseURL + "/models"
		} else {
			endpoint = baseURL + "/v1beta/models"
		}
	default:
		return nil, fmt.Errorf("unsupported format %q", format)
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	switch format {
	case "anthropic":
		req.Header.Set("x-api-key", apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		req.Header.Set("x-goog-api-key", apiKey)
	default:
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream HTTP %d: %s", resp.StatusCode, clipBody(string(body)))
	}

	var rawIDs []string
	if format == "gemini" {
		var parsed struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, fmt.Errorf("decode gemini models: %w", err)
		}
		for _, m := range parsed.Models {
			id := strings.TrimPrefix(strings.TrimSpace(m.Name), "models/")
			if id != "" {
				rawIDs = append(rawIDs, id)
			}
		}
	} else {
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, fmt.Errorf("decode models: %w", err)
		}
		for _, m := range parsed.Data {
			id := strings.TrimSpace(m.ID)
			if id != "" {
				rawIDs = append(rawIDs, id)
			}
		}
	}

	slices.Sort(rawIDs)
	return slices.Compact(rawIDs), nil
}
