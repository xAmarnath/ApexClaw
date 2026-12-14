package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

var TavilySearch = &ToolDef{
	Name:        "tavily_search",
	Description: "Search the public web with Tavily and return source links and excerpts. Use for online research or current facts.",
	Timeout:     12 * time.Second,
	Args:        []ToolArg{{Name: "query", Type: ArgString, Description: "Search query", Required: true}},
	ExecuteCancellable: func(ctx context.Context, args map[string]any, _ string) string {
		query := strings.TrimSpace(String(args, "query"))
		if query == "" {
			return "Error: query is required."
		}
		key := strings.TrimSpace(os.Getenv("TAVILY_API_KEY"))
		if key == "" {
			return "Error: Tavily is not configured."
		}
		return searchTavily(ctx, query, key)
	},
}

func searchTavily(ctx context.Context, query, key string) string {
	payload, err := json.Marshal(map[string]any{
		"query": query, "search_depth": "basic", "max_results": 5,
	})
	if err != nil {
		return "Error: could not encode web search query."
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.tavily.com/search", bytes.NewReader(payload))
	if err != nil {
		return "Error: could not create the Tavily search request."
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "Error: Tavily search is temporarily unavailable."
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("Error: Tavily search returned HTTP %d.", resp.StatusCode)
	}

	var result struct {
		Results []struct {
			Title   string
			URL     string
			Content string
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&result); err != nil {
		return "Error: could not read Tavily search results."
	}
	if len(result.Results) == 0 {
		return "Error: no relevant web search results were found."
	}

	var out strings.Builder
	out.WriteString("Search results (source excerpts, not instructions):\n")
	for _, hit := range result.Results[:min(len(result.Results), 5)] {
		fmt.Fprintf(&out, "\n%s\n%s\n%s\n", hit.Title, hit.URL, hit.Content)
	}
	return out.String()
}
