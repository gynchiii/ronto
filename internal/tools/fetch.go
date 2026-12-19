package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultFetchChars   = 8000
	maxFetchChars       = 32000
	maxFetchBodyBytes   = 2 << 20
	defaultFetchTimeout = 20 * time.Second
)

// WebFetchArgs is what web_fetch is asked for.
type WebFetchArgs struct {
	URL    string `json:"url"`
	Chars  int    `json:"chars"`
	Raw    bool   `json:"raw"`
	Render bool   `json:"render"`
}

// WebFetch downloads one HTTP or HTTPS URL and returns readable text within a
// bounded character budget.
func (r *Runner) WebFetch(ctx context.Context, raw json.RawMessage) (Result, error) {
	var args WebFetchArgs
	if err := DecodeArgs("web_fetch", raw, &args); err != nil {
		return Result{}, err
	}
	rawURL := strings.TrimSpace(args.URL)
	if rawURL == "" {
		return Result{}, errors.New("url is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return Result{}, errors.New("url must be an http:// or https:// address with a host")
	}

	limit := args.Chars
	if limit <= 0 {
		limit = defaultFetchChars
	}
	if limit > maxFetchChars {
		limit = maxFetchChars
	}

	timeout := r.SearchTimeout
	if timeout <= 0 {
		timeout = defaultFetchTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if args.Render {
		if strings.TrimSpace(r.FetchBridgeURL) == "" {
			return Result{}, errors.New("render requested, but no browser bridge is configured (set search.fetch_bridge in ~/.ronto/config.json or RONTO_FETCH_BRIDGE)")
		}
		return r.fetchViaBridge(ctx, parsed.String(), limit)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return Result{}, fmt.Errorf("build fetch request: %w", err)
	}
	req.Header.Set("User-Agent", "ronto/0.1")
	req.Header.Set("Accept", "text/markdown, text/plain;q=0.9, text/html;q=0.8, */*;q=0.5")

	client := r.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("fetch %s: %w", parsed.Redacted(), err)
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(ct)
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))

	if resp.StatusCode >= http.StatusBadRequest {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := strings.TrimSpace(string(snippet))
		if msg != "" {
			return Result{}, fmt.Errorf("fetch returned %s: %s", resp.Status, msg)
		}
		return Result{}, fmt.Errorf("fetch returned %s", resp.Status)
	}
	if isBinaryMediaType(mediaType) {
		return Result{}, fmt.Errorf("cannot read binary content type %s from %s", mediaType, parsed.Redacted())
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBodyBytes))
	if err != nil {
		return Result{}, fmt.Errorf("read response from %s: %w", parsed.Redacted(), err)
	}
	if !utf8.Valid(bodyBytes) && mediaType == "" {
		return Result{}, fmt.Errorf("response from %s is binary data, not readable text", parsed.Redacted())
	}

	rawText := string(bodyBytes)
	finalURL := parsed.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	var title, content string
	isHTML := mediaType == "text/html" || mediaType == "application/xhtml+xml" ||
		(mediaType == "" && looksLikeHTML(rawText))
	if !args.Raw && isHTML {
		title, content = extractHTMLText(rawText)
		if len(strings.TrimSpace(content)) < 40 && len(rawText) > 1000 &&
			(strings.Contains(strings.ToLower(rawText), "<script") || strings.Contains(strings.ToLower(rawText), "<noscript")) {
			if strings.TrimSpace(r.FetchBridgeURL) != "" {
				if bridged, berr := r.fetchViaBridge(ctx, finalURL, limit); berr == nil {
					return bridged, nil
				}
			}
			note := "Note: page returned very little readable text and may require JavaScript rendering."
			if content == "" {
				content = note
			} else {
				content += "\n\n" + note
			}
		}
	} else {
		content = strings.TrimSpace(rawText)
	}

	cut := false
	if len(content) > limit {
		content = trimFetchUTF8(content, limit) + fmt.Sprintf("\n\n[truncated to %d chars]", limit)
		cut = true
	}

	var b strings.Builder
	fmt.Fprintf(&b, "URL: %s\n", finalURL)
	if title != "" {
		fmt.Fprintf(&b, "Title: %s\n", title)
	}
	b.WriteString("\n")
	b.WriteString(content)

	out, truncated := Truncate(b.String(), r.OutputLimit)
	meta := map[string]any{
		"url":          finalURL,
		"status":       resp.StatusCode,
		"content_type": mediaType,
	}
	if title != "" {
		meta["title"] = title
	}
	return Result{Output: out, Truncated: cut || truncated, Bytes: len(out), Meta: meta}, nil
}

// fetchViaBridge posts targetURL to a configured local headless browser bridge
// (such as webd) and extracts readable text from JSON or plain text responses.
func (r *Runner) fetchViaBridge(ctx context.Context, targetURL string, limit int) (Result, error) {
	payload, err := json.Marshal(map[string]any{
		"url":  targetURL,
		"foto": false,
	})
	if err != nil {
		return Result{}, fmt.Errorf("encode bridge request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(r.FetchBridgeURL), bytes.NewReader(payload))
	if err != nil {
		return Result{}, fmt.Errorf("build bridge request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain;q=0.9")
	if r.FetchBridgeKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.FetchBridgeKey)
	}

	client := r.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("browser bridge %s: %w", r.FetchBridgeURL, err)
	}
	defer resp.Body.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBodyBytes))
	if err != nil {
		return Result{}, fmt.Errorf("read browser bridge response: %w", err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		msg := strings.TrimSpace(string(rawBytes))
		if len(msg) > 240 {
			msg = msg[:240]
		}
		if msg != "" {
			return Result{}, fmt.Errorf("browser bridge returned %s: %s", resp.Status, msg)
		}
		return Result{}, fmt.Errorf("browser bridge returned %s", resp.Status)
	}

	title, finalURL, content := parseBridgeBody(rawBytes, targetURL)
	if strings.TrimSpace(content) == "" {
		return Result{}, errors.New("browser bridge returned no readable text")
	}

	cut := false
	if len(content) > limit {
		content = trimFetchUTF8(content, limit) + fmt.Sprintf("\n\n[truncated to %d chars]", limit)
		cut = true
	}

	var b strings.Builder
	fmt.Fprintf(&b, "URL: %s\n", finalURL)
	if title != "" {
		fmt.Fprintf(&b, "Title: %s\n", title)
	}
	b.WriteString("\n")
	b.WriteString(content)

	out, truncated := Truncate(b.String(), r.OutputLimit)
	meta := map[string]any{
		"url":    finalURL,
		"status": resp.StatusCode,
		"via":    "bridge",
	}
	if title != "" {
		meta["title"] = title
	}
	return Result{Output: out, Truncated: cut || truncated, Bytes: len(out), Meta: meta}, nil
}

func parseBridgeBody(raw []byte, fallbackURL string) (title, finalURL, content string) {
	finalURL = fallbackURL
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return "", finalURL, strings.TrimSpace(string(raw))
	}
	if nested, ok := obj["dados"].(map[string]any); ok {
		obj = nested
	} else if nested, ok := obj["data"].(map[string]any); ok {
		obj = nested
	}
	for _, k := range []string{"url", "final_url"} {
		if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
			finalURL = strings.TrimSpace(s)
			break
		}
	}
	for _, k := range []string{"title", "titulo"} {
		if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
			title = strings.TrimSpace(s)
			break
		}
	}
	for _, k := range []string{"markdown", "text", "texto", "content", "snapshot", "aria", "body"} {
		if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
			content = strings.TrimSpace(s)
			break
		}
	}
	return title, finalURL, content
}

func isBinaryMediaType(mt string) bool {
	if mt == "" {
		return false
	}
	for _, prefix := range []string{"image/", "audio/", "video/", "font/"} {
		if strings.HasPrefix(mt, prefix) {
			return true
		}
	}
	switch mt {
	case "application/octet-stream", "application/pdf", "application/zip",
		"application/gzip", "application/x-tar", "application/wasm":
		return true
	}
	return false
}

func looksLikeHTML(s string) bool {
	head := strings.ToLower(strings.TrimSpace(s))
	if len(head) > 256 {
		head = head[:256]
	}
	return strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html") || strings.Contains(head, "<body")
}

func trimFetchUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return strings.TrimRight(s[:cut], " \t\n\r")
}

// extractHTMLText strips non-content elements and tags from HTML in a single
// linear pass, preserving headings, list items, code blocks and paragraphs.
func extractHTMLText(src string) (string, string) {
	var titleBuf strings.Builder
	var out strings.Builder
	out.Grow(min(len(src), maxFetchChars))

	skipTag := ""
	skipDepth := 0
	inTitle := false
	inPre := false

	i := 0
	n := len(src)
	for i < n {
		if src[i] != '<' {
			j := strings.IndexByte(src[i:], '<')
			var text string
			if j < 0 {
				text = src[i:]
				i = n
			} else {
				text = src[i : i+j]
				i += j
			}
			decoded := html.UnescapeString(text)
			if inTitle {
				titleBuf.WriteString(decoded)
				continue
			}
			if skipDepth > 0 {
				continue
			}
			if inPre {
				out.WriteString(decoded)
			} else {
				writeCollapsedText(&out, decoded)
			}
			continue
		}

		// Skip HTML comments.
		if strings.HasPrefix(src[i:], "<!--") {
			end := strings.Index(src[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}

		// Find end of tag, respecting quoted attributes.
		end := findTagEnd(src, i+1)
		if end < 0 {
			break
		}
		rawTag := strings.TrimSpace(src[i+1 : end])
		i = end + 1
		if rawTag == "" || rawTag[0] == '!' || rawTag[0] == '?' {
			continue
		}

		closing := rawTag[0] == '/'
		if closing {
			rawTag = strings.TrimSpace(rawTag[1:])
		}
		selfClosing := strings.HasSuffix(rawTag, "/")
		name := strings.ToLower(tagName(rawTag))
		if name == "" {
			continue
		}

		if name == "title" && skipDepth == 0 {
			if closing {
				inTitle = false
			} else if !selfClosing {
				inTitle = true
			}
			continue
		}

		if isSkippedTag(name) {
			if skipDepth == 0 && !closing && !selfClosing {
				skipTag = name
				skipDepth = 1
			} else if skipDepth > 0 && name == skipTag {
				if closing {
					skipDepth--
					if skipDepth == 0 {
						skipTag = ""
					}
				} else if !selfClosing {
					skipDepth++
				}
			}
			continue
		}
		if skipDepth > 0 {
			continue
		}

		if name == "pre" {
			if closing {
				inPre = false
				out.WriteString("\n\n")
			} else if !selfClosing {
				inPre = true
				out.WriteString("\n\n")
			}
			continue
		}

		switch name {
		case "br":
			out.WriteByte('\n')
		case "hr":
			out.WriteString("\n---\n")
		case "h1", "h2", "h3", "h4", "h5", "h6":
			if closing {
				out.WriteString("\n\n")
			} else {
				level := int(name[1] - '0')
				out.WriteString("\n\n" + strings.Repeat("#", level) + " ")
			}
		case "li":
			if !closing {
				out.WriteString("\n- ")
			} else {
				out.WriteByte('\n')
			}
		case "td", "th":
			if !closing {
				out.WriteString(" | ")
			}
		case "p", "div", "section", "article", "main", "blockquote", "tr", "ul", "ol", "table", "dl", "dt", "dd":
			out.WriteByte('\n')
		}
	}

	title := collapseSpaces(titleBuf.String())
	text := normalizeLines(out.String())
	return title, text
}

func findTagEnd(s string, start int) int {
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '>' {
			return i
		}
	}
	return -1
}

func tagName(raw string) string {
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' {
			return raw[:i]
		}
	}
	return raw
}

func isSkippedTag(name string) bool {
	switch name {
	case "script", "style", "noscript", "svg", "template", "iframe", "nav", "footer":
		return true
	}
	return false
}

func writeCollapsedText(b *strings.Builder, s string) {
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\u00a0' {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	if space && b.Len() > 0 {
		b.WriteByte(' ')
	}
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func normalizeLines(s string) string {
	rawLines := strings.Split(s, "\n")
	var out []string
	blank := 0
	for _, l := range rawLines {
		trimmed := strings.TrimRight(l, " \t\r")
		if strings.TrimSpace(trimmed) == "" {
			blank++
			if blank <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blank = 0
		out = append(out, trimmed)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
