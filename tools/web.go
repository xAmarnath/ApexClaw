package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var WebFetch = &ToolDef{
	Name:        "web_fetch",
	Description: "Fetch the plain-text content of a URL (no JavaScript execution)",
	Timeout:     45 * time.Second,
	MaxOutput:   24 * 1024,
	Args: []ToolArg{
		{Name: "url", Type: ArgString, Description: "The full URL to fetch", Required: true},
	},
	ExecuteCancellable: func(ctx context.Context, args map[string]any, _ string) string {
		rawURL := String(args, "url")
		if rawURL == "" {
			return "Error: url is required"
		}
		if _, err := url.ParseRequestURI(rawURL); err != nil {
			return fmt.Sprintf("Error: invalid URL: %v", err)
		}
		if err := ValidateExternalURL(rawURL); err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		client := &http.Client{Timeout: 20 * time.Second}
		req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
		if err != nil {
			return fmt.Sprintf("Error building request: %v", err)
		}
		req.Header.Set("User-Agent", "ApexClaw/1.0")
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Sprintf("Error fetching URL: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return fmt.Sprintf("Error: page returned HTTP %d.", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
		if err != nil {
			return fmt.Sprintf("Error reading body: %v", err)
		}
		text := strings.TrimSpace(string(body))
		return fmt.Sprintf("HTTP %d\n\n%s", resp.StatusCode, text)
	},
}

var WebSearch = &ToolDef{
	Name:        "web_search",
	Description: "Search the public web and return source links and excerpts. For straightforward questions, answer from the first relevant results.",
	Args: []ToolArg{
		{Name: "query", Type: ArgString, Description: "Search query string", Required: true},
	},
	ExecuteCancellable: func(ctx context.Context, args map[string]any, _ string) string {
		query := strings.TrimSpace(String(args, "query"))
		if query == "" {
			return "Error: query is required"
		}

		if key := strings.TrimSpace(os.Getenv("TAVILY_API_KEY")); key != "" {
			return searchTavily(ctx, query, key)
		}

		apiURL := fmt.Sprintf(
			"https://api.duckduckgo.com/?q=%s&format=json&no_html=1&skip_disambig=1",
			url.QueryEscape(query),
		)

		client := &http.Client{Timeout: 15 * time.Second}
		req, _ := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
		req.Header.Set("User-Agent", "ApexClaw/1.0")
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Sprintf("Error: search failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return fmt.Sprintf("Error: search returned HTTP %d.", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		if err != nil {
			return "Error: could not read search results."
		}

		var result struct {
			AbstractText  string `json:"AbstractText"`
			AbstractURL   string `json:"AbstractURL"`
			Answer        string `json:"Answer"`
			RelatedTopics []struct {
				Text     string `json:"Text"`
				FirstURL string `json:"FirstURL"`
			} `json:"RelatedTopics"`
		}

		if err := json.Unmarshal(body, &result); err != nil {
			return fmt.Sprintf("Error: could not parse search results: %v", err)
		}

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Search: %s\n\n", query))

		if result.Answer != "" {
			fmt.Fprintf(&sb, "Answer: %s\n\n", result.Answer)
		}
		if result.AbstractText != "" {
			fmt.Fprintf(&sb, "Summary: %s\nSource: %s\n\n", result.AbstractText, result.AbstractURL)
		}
		if len(result.RelatedTopics) > 0 {
			sb.WriteString("Related:\n")
			limit := min(len(result.RelatedTopics), 5)
			for _, t := range result.RelatedTopics[:limit] {
				if t.Text != "" {
					fmt.Fprintf(&sb, "• %s\n  %s\n", t.Text, t.FirstURL)
				}
			}
		}

		out := strings.TrimSpace(sb.String())
		if out == fmt.Sprintf("Search: %s", query) {
			return "Error: no relevant web search results were found."
		}
		return out
	},
}
