// Package extract turns HTML documents into titles, metadata, readable text and
// resolved links.
package extract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"golang.org/x/net/html"

	"github.com/rsdenck/rdkrawler/internal/urlx"
)

// Result is the extracted representation of an HTML document.
type Result struct {
	Title       string
	Description string
	Canonical   string
	Lang        string
	Metadata    map[string]string
	Text        string
	Links       []string
	Fingerprint string
}

var skippedTags = map[string]bool{
	"script":   true,
	"style":    true,
	"noscript": true,
	"template": true,
	"svg":      true,
	"canvas":   true,
	"iframe":   true,
}

// HTML parses body (fetched from documentURL) and extracts its content. All
// links are resolved against the document's base element or URL.
func HTML(documentURL string, body []byte) (*Result, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, errors.New("empty document")
	}

	result := &Result{Metadata: map[string]string{}}

	base, err := url.Parse(documentURL)
	if err != nil {
		return nil, fmt.Errorf("parse document url %q: %w", documentURL, err)
	}

	tokenizer := html.NewTokenizer(bytes.NewReader(body))
	var (
		text      strings.Builder
		title     strings.Builder
		canonical string
		baseHref  string
		skipStack []string
		inTitle   bool
		rawLinks  []string
	)

	for {
		tt := tokenizer.Next()
		switch tt {
		case html.ErrorToken:
			if err := tokenizer.Err(); err != nil && !errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("parse html: %w", err)
			}
			goto done
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokenizer.Token()
			tag := strings.ToLower(token.Data)

			if tag == "html" && result.Lang == "" {
				if lang := attr(token, "lang"); lang != "" {
					result.Lang = lang
				}
			}

			if skippedTags[tag] {
				if tt == html.SelfClosingTagToken {
					break
				}
				skipStack = append(skipStack, tag)
				break
			}

			switch tag {
			case "title":
				inTitle = true
			case "meta":
				key := firstNonEmpty(strings.ToLower(attr(token, "name")), strings.ToLower(attr(token, "property")))
				content := strings.TrimSpace(attr(token, "content"))
				if key != "" && content != "" {
					result.Metadata[key] = content
				}
			case "link":
				if strings.EqualFold(attr(token, "rel"), "canonical") {
					if href := strings.TrimSpace(attr(token, "href")); href != "" {
						canonical = href
					}
				}
			case "base":
				if baseHref == "" {
					if href := strings.TrimSpace(attr(token, "href")); href != "" {
						baseHref = href
					}
				}
			case "a":
				if href := strings.TrimSpace(attr(token, "href")); href != "" {
					rawLinks = append(rawLinks, href)
				}
			}
		case html.EndTagToken:
			token := tokenizer.Token()
			tag := strings.ToLower(token.Data)
			if len(skipStack) > 0 && skipStack[len(skipStack)-1] == tag {
				skipStack = skipStack[:len(skipStack)-1]
				break
			}
			if tag == "title" {
				inTitle = false
			}
		case html.TextToken:
			if len(skipStack) > 0 {
				break
			}
			textToken := tokenizer.Token().Data
			if inTitle {
				title.WriteString(textToken)
				break
			}
			text.WriteString(textToken)
			text.WriteByte(' ')
		}
	}

done:
	result.Title = normalizeSpace(title.String())
	result.Description = result.Metadata["description"]
	if result.Description == "" {
		result.Description = result.Metadata["og:description"]
	}

	if baseHref != "" {
		if resolved, err := base.Parse(baseHref); err == nil {
			base = resolved
		}
	}
	if canonical != "" {
		if resolved, err := base.Parse(canonical); err == nil {
			result.Canonical = resolved.String()
		}
	}

	result.Text = normalizeSpace(text.String())
	if result.Text != "" {
		result.Fingerprint = Fingerprint(result.Text)
	}

	seen := make(map[string]bool, len(rawLinks))
	for _, ref := range rawLinks {
		resolved, err := urlx.Resolve(base.String(), ref)
		if err != nil || seen[resolved] {
			continue
		}
		seen[resolved] = true
		result.Links = append(result.Links, resolved)
	}

	return result, nil
}

// Fingerprint returns the SHA-256 hex digest of normalized text.
func Fingerprint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func attr(token html.Token, key string) string {
	for _, a := range token.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
