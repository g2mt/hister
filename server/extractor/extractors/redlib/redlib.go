// SPDX-License-Identifier: AGPL-3.0-or-later

// Package redlib extracts content from Redlib (alternative Reddit frontend)
// instances, including the default instance and any configured extra domains.
package redlib

import (
	"fmt"
	stdhtml "html"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/extractor/sdk"
	"github.com/asciimoo/nogon/server/extractor/textutil"
	"github.com/asciimoo/nogon/server/extractor/urlutil"
	"github.com/asciimoo/nogon/server/sanitizer"
)

// defaultDomains are the built-in Redlib domains always matched.
var defaultDomains = []string{
	"redlib.catsarch.com",
}

// RedlibExtractor extracts content from Redlib post pages.
type RedlibExtractor struct {
	cfg *sdk.Config
}

// Keep this assertion so missing or mismatched SDK methods fail compilation.
var _ sdk.Extractor = (*RedlibExtractor)(nil)

// redlibPost holds parsed post data.
type redlibPost struct {
	Title        string
	Author       string
	Subreddit    string
	Score        string
	Published    string
	Flair        string
	Link         string
	BodyText     string
	BodyHTML     string
	PostID       string
	CommentCount string
	Comments     []redlibComment
}

// redlibComment holds parsed comment data.
type redlibComment struct {
	ID        string
	Author    string
	Score     string
	Published string
	Text      string
	HTML      string
	Depth     int
}

// Name returns a short human-readable identifier used in log messages and as
// the YAML config key (lowercased).
func (e *RedlibExtractor) Name() string {
	return "Redlib"
}

// Description returns a short summary of what this extractor does.
func (e *RedlibExtractor) Description() string {
	return "Extracts a Redlib post and every comment already present on its post page."
}

// Capabilities declares which phases this extractor participates in.
func (e *RedlibExtractor) Capabilities() sdk.Capabilities {
	return sdk.Capabilities{Extract: true, Preview: true}
}

// GetConfig returns the applied configuration or default values.
func (e *RedlibExtractor) GetConfig() *sdk.Config {
	if e.cfg == nil {
		return &sdk.Config{
			Enable: true,
			Options: map[string]any{
				"domains": []string{},
			},
		}
	}
	return e.cfg
}

// Match reports whether this extractor should handle the given document.
func (e *RedlibExtractor) Match(d *sdk.Document) bool {
	_, _, ok := redlibPostURL(d.URL, e.GetConfig())
	return ok
}

// redlibPostURL checks whether rawURL points to a Redlib post page and
// returns the post ID, the (optional) subreddit name, and whether it matched.
func redlibPostURL(rawURL string, cfg *sdk.Config) (string, string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !isMatchingHost(host, cfg) {
		return "", "", false
	}

	trimmedPath := strings.ToLower(strings.TrimSuffix(u.Path, "/"))
	for _, suffix := range []string{".json", ".rss", ".xml"} {
		if strings.HasSuffix(trimmedPath, suffix) {
			return "", "", false
		}
	}

	parts := pathParts(u.Path)
	if len(parts) >= 4 && strings.EqualFold(parts[0], "r") && strings.EqualFold(parts[2], "comments") && validRedlibID(parts[3]) {
		return strings.ToLower(parts[3]), parts[1], true
	}
	if len(parts) >= 2 && strings.EqualFold(parts[0], "comments") && validRedlibID(parts[1]) {
		return strings.ToLower(parts[1]), "", true
	}
	return "", "", false
}

// isMatchingHost checks if the host matches a configured Redlib domain.
func isMatchingHost(host string, cfg *sdk.Config) bool {
	domainList := []any{}
	if cfg != nil {
		if list, ok := cfg.Options["domains"].([]any); ok {
			domainList = list
		}
	}
	if len(domainList) == 0 {
		for _, domain := range defaultDomains {
			if host == domain {
				return true
			}
		}
	} else {
		for _, item := range domainList {
			if s, ok := item.(string); ok && strings.ToLower(s) == host {
				return true
			}
		}
	}
	return false
}

// pathParts splits a URL path into non-empty segments.
func pathParts(path string) []string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 1 && parts[0] == "" {
		return nil
	}
	return parts
}

// validRedlibID checks whether id looks like a Reddit/Redlib base36 post ID.
func validRedlibID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// Extract rewrites the document before it is added to the search index.
func (e *RedlibExtractor) Extract(d *sdk.Document) sdk.ExtractResult {
	post, err := parseRedlibPost(d, e.GetConfig())
	if err != nil {
		return sdk.ExtractFallback(err)
	}

	d.Title = post.Title
	d.Text = redlibPostText(post)
	if d.Metadata == nil {
		d.Metadata = make(map[string]any)
	}
	d.Metadata["type"] = "redlib"
	setMetadata(d.Metadata, "description", post.BodyText)
	setMetadata(d.Metadata, "author", post.Author)
	setMetadata(d.Metadata, "subreddit", post.Subreddit)
	setMetadata(d.Metadata, "published", post.Published)
	setMetadata(d.Metadata, "score", post.Score)
	setMetadata(d.Metadata, "flair", post.Flair)
	setMetadata(d.Metadata, "link", post.Link)
	setMetadata(d.Metadata, "post_id", post.PostID)
	d.Metadata["comments"] = len(post.Comments)

	return sdk.Extracted()
}

// setMetadata sets a metadata key if the value is non-empty.
func setMetadata(metadata map[string]any, key, value string) {
	if value != "" {
		metadata[key] = value
	}
}

// Preview returns a rendered representation of the document for the preview panel.
func (e *RedlibExtractor) Preview(d *sdk.Document) sdk.PreviewResult {
	post, err := parseRedlibPost(d, e.GetConfig())
	if err != nil {
		return sdk.PreviewFallback(err)
	}

	var b strings.Builder
	if post.Title != "" {
		fmt.Fprintf(&b, `<h2><a href="%s">%s</a></h2>`, stdhtml.EscapeString(d.URL), stdhtml.EscapeString(post.Title))
	}
	parts := make([]string, 0, 5)
	if post.Author != "" {
		parts = append(parts, "submitted by <strong>"+stdhtml.EscapeString(post.Author)+"</strong>")
	}
	if post.Subreddit != "" {
		parts = append(parts, "to "+stdhtml.EscapeString(post.Subreddit))
	}
	if post.Score != "" {
		parts = append(parts, stdhtml.EscapeString(post.Score)+" points")
	}
	if post.Published != "" {
		parts = append(parts, stdhtml.EscapeString(post.Published))
	}
	if post.Flair != "" {
		parts = append(parts, "flair: "+stdhtml.EscapeString(post.Flair))
	}
	if len(parts) > 0 {
		fmt.Fprintf(&b, "<p>%s</p>", strings.Join(parts, " &middot; "))
	}
	if post.BodyHTML != "" {
		b.WriteString(post.BodyHTML)
	}
	if post.Link != "" {
		fmt.Fprintf(&b, `<p><a href="%s">View linked content</a></p>`, stdhtml.EscapeString(post.Link))
	}
	if len(post.Comments) > 0 {
		b.WriteString("<hr><h2>Comments</h2>")
		baseDepth := post.Comments[0].Depth
		for _, comment := range post.Comments[1:] {
			if comment.Depth < baseDepth {
				baseDepth = comment.Depth
			}
		}
		for _, comment := range post.Comments {
			depth := min(max(comment.Depth-baseDepth, 0), 12)
			fmt.Fprintf(&b, `<div style="margin-left:%dem">`, depth*2)
			commentParts := make([]string, 0, 3)
			if comment.Author != "" {
				commentParts = append(commentParts, "<strong>"+stdhtml.EscapeString(comment.Author)+"</strong>")
			}
			if comment.Score != "" {
				commentParts = append(commentParts, stdhtml.EscapeString(comment.Score)+" points")
			}
			if comment.Published != "" {
				commentParts = append(commentParts, stdhtml.EscapeString(comment.Published))
			}
			if len(commentParts) > 0 {
				fmt.Fprintf(&b, "<p>%s</p>", strings.Join(commentParts, " &middot; "))
			}
			b.WriteString(comment.HTML)
			b.WriteString("</div>")
		}
	}

	return sdk.Previewed(sdk.PreviewResponse{Content: sanitizer.SanitizeHTML(b.String())})
}

// parseRedlibPost extracts post and comment data from the document HTML.
func parseRedlibPost(d *sdk.Document, cfg *sdk.Config) (*redlibPost, error) {
	postID, subreddit, ok := redlibPostURL(d.URL, cfg)
	if !ok {
		return nil, fmt.Errorf("not a Redlib post page")
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(d.HTML))
	if err != nil {
		return nil, err
	}

	post := &redlibPost{PostID: postID, Subreddit: subreddit}
	base, _ := url.Parse(d.URL)

	// Find the post container.
	postRoot := findRedlibPost(doc)
	if postRoot != nil {
		parseRedlibPostElement(post, postRoot, doc, base)
	}

	// Parse comments from the thread containers.
	post.Comments = parseRedlibComments(doc, base, post.PostID)

	// Fill in missing fields from meta tags and page title.
	post.Title = firstValue(
		post.Title,
		firstPageMeta(doc, `meta[name="title"]`, `meta[name="og:title"]`, `meta[name="twitter:title"]`),
	)
	post.Author = firstValue(
		post.Author,
		firstPageMeta(doc, `meta[name="author"]`),
	)
	post.Subreddit = normalizeRedlibSubreddit(post.Subreddit)
	post.Title = cleanRedlibTitle(post.Title, post.Subreddit)
	post.Link = meaningfulRedlibLink(post.Link, d.URL, post.PostID)

	if post.Title == "" && post.BodyText == "" && post.Link == "" && len(post.Comments) == 0 {
		return nil, fmt.Errorf("redlib post has no content")
	}
	return post, nil
}

// findRedlibPost locates the post container element in the document.
func findRedlibPost(doc *goquery.Document) *goquery.Selection {
	selectors := []string{
		`div.post.highlighted`,
		`div.post`,
	}
	for _, selector := range selectors {
		candidates := doc.Find(selector)
		if candidates.Length() == 0 {
			continue
		}
		// Prefer the one inside a <main> element.
		main := doc.Find("main").Find(selector)
		if main.Length() > 0 {
			return main.First()
		}
		return candidates.First()
	}
	return nil
}

// parseRedlibPostElement extracts post fields from the post DOM node.
func parseRedlibPostElement(post *redlibPost, root *goquery.Selection, doc *goquery.Document, base *url.URL) {
	// Title: remove flair element from h1 before extracting text.
	titleRoot := root.Find(`h1.post_title`).First()
	if titleRoot.Length() > 0 {
		titleRoot.Find(`a.post_flair`).Remove()
		post.Title = textutil.SelectionText(titleRoot)
	}
	if post.Title == "" {
		post.Title = firstPageMeta(doc, `meta[name="title"]`, `meta[name="og:title"]`, `meta[name="twitter:title"]`)
	}
	if post.Title == "" {
		post.Title = textutil.SelectionText(doc.Find("title").First())
	}

	// Author: text is "u/username", strip the "u/" prefix.
	if authorRaw := firstSelectionText(root, `a.post_author`); authorRaw != "" {
		post.Author = strings.TrimPrefix(authorRaw, "u/")
	}
	if post.Author == "" {
		post.Author = strings.TrimPrefix(firstPageMeta(doc, `meta[name="author"]`), "u/")
	}

	// Subreddit: text is "r/community", strip "r/" but keep for metadata.
	if subRaw := firstSelectionText(root, `a.post_subreddit`); subRaw != "" {
		post.Subreddit = strings.TrimPrefix(subRaw, "r/")
	}

	// Score: the <div class="post_score"> has full number in title attribute.
	post.Score = firstSelectionAttr(root, "title", `div.post_score`)
	if post.Score == "" {
		post.Score = firstSelectionText(root, `div.post_score`)
	}

	// Published: <span class="created" title="...">
	post.Published = firstSelectionAttr(root, "title", `span.created`)

	// Flair: <a class="post_flair"> inside h1.post_title.
	post.Flair = firstSelectionText(root, `h1.post_title a.post_flair`)

	// Post body.
	body := root.Find(`div.post_body`).First()
	if body.Length() > 0 {
		// Remove poll content from body text.
		poll := body.Find(`div.post_poll`)
		if poll.Length() > 0 {
			poll.Remove()
		}
		post.BodyText = textutil.SelectionText(body)
		urlutil.RewriteURLs(body, base)
		post.BodyHTML, _ = body.Html()
	}

	// Link for link posts.
	post.Link = firstSelectionAttr(root, "href", `a#post_url`)
	post.Link = urlutil.ResolveURL(base, strings.TrimSpace(post.Link))
	post.Link = meaningfulRedlibLink(post.Link, "", post.PostID)
}

// parseRedlibComments extracts all comments from the document.
func parseRedlibComments(doc *goquery.Document, base *url.URL, postID string) []redlibComment {
	// Comments are inside <div class="thread"> containers within #column_one.
	scope := doc.Find(`#column_one`)
	if scope.Length() == 0 {
		scope = doc.Find(`main`)
	}

	var comments []redlibComment
	scope.Find(`div.thread`).Each(func(_ int, thread *goquery.Selection) {
		// Each thread contains a top-level comment tree.
		top := thread.Find(`div.comment`).First()
		if top.Length() > 0 {
			parseRedlibCommentTree(top, base, 0, &comments)
		}
	})
	return comments
}

// parseRedlibCommentTree recursively extracts a comment and its replies.
func parseRedlibCommentTree(root *goquery.Selection, base *url.URL, depth int, comments *[]redlibComment) {
	if root.Length() == 0 {
		return
	}

	comment := redlibComment{
		ID:    redlibCommentID(root),
		Depth: depth,
	}

	// Author: <a class="comment_author">, text is "u/username".
	if authorRaw := firstSelectionText(root, `a.comment_author`); authorRaw != "" {
		comment.Author = strings.TrimPrefix(authorRaw, "u/")
	}

	// Score: <p class="comment_score" title="{full}">{display}</p>
	comment.Score = firstSelectionAttr(root, "title", `p.comment_score`)
	if comment.Score == "" {
		comment.Score = firstSelectionText(root, `p.comment_score`)
	}

	// Published: <a class="created" title="{timestamp}">
	comment.Published = firstSelectionAttr(root, "title", `a.created`)

	// Body: <div class="comment_body">
	body := root.Find(`div.comment_body`).First()
	if body.Length() > 0 {
		comment.Text = textutil.SelectionText(body)
		urlutil.RewriteURLs(body, base)
		comment.HTML, _ = body.Html()
	}

	if comment.Text != "" || comment.Author != "" || comment.ID != "" {
		*comments = append(*comments, comment)
	}

	// Recursively process replies in <blockquote class="replies">.
	replies := root.Find(`blockquote.replies > div.comment`)
	replies.Each(func(_ int, reply *goquery.Selection) {
		parseRedlibCommentTree(reply, base, depth+1, comments)
	})
}

// redlibCommentID extracts the comment ID from the id attribute of the comment div.
func redlibCommentID(root *goquery.Selection) string {
	return strings.TrimSpace(root.AttrOr("id", ""))
}

// redlibPostText formats the post as plain text for indexing.
func redlibPostText(post *redlibPost) string {
	var b strings.Builder
	// Lead with the post body so search result snippets show the post
	// description instead of its metadata or comments.
	if post.BodyText != "" {
		b.WriteString(post.BodyText)
		b.WriteString("\n\n")
	}
	b.WriteString(post.Title)
	if post.Author != "" {
		b.WriteString("\nsubmitted by ")
		b.WriteString(post.Author)
	}
	if post.Subreddit != "" {
		b.WriteString("\nsubreddit: ")
		b.WriteString(post.Subreddit)
	}
	if post.Score != "" {
		b.WriteString("\nscore: ")
		b.WriteString(post.Score)
	}
	if post.Flair != "" {
		b.WriteString("\nflair: ")
		b.WriteString(post.Flair)
	}
	if post.Link != "" {
		b.WriteString("\n\nlink: ")
		b.WriteString(post.Link)
	}
	if len(post.Comments) > 0 {
		b.WriteString("\n\nComments")
		baseDepth := post.Comments[0].Depth
		for _, comment := range post.Comments[1:] {
			if comment.Depth < baseDepth {
				baseDepth = comment.Depth
			}
		}
		for _, comment := range post.Comments {
			indent := strings.Repeat("  ", max(comment.Depth-baseDepth, 0))
			b.WriteString("\n\n")
			b.WriteString(indent)
			if comment.Author != "" {
				b.WriteString(comment.Author)
			}
			if comment.Score != "" {
				fmt.Fprintf(&b, " [%s points]", comment.Score)
			}
			if comment.Text != "" {
				for line := range strings.SplitSeq(comment.Text, "\n") {
					b.WriteString("\n")
					b.WriteString(indent)
					b.WriteString(line)
				}
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// meaningfulRedlibLink returns the linked URL if it differs from the post page itself.
func meaningfulRedlibLink(rawLink, pageURL, postID string) string {
	rawLink = strings.TrimSpace(rawLink)
	if rawLink == "" {
		return ""
	}
	linkURL, err := url.Parse(rawLink)
	if err != nil || (linkURL.Scheme != "http" && linkURL.Scheme != "https") {
		return ""
	}
	if pageURL != "" {
		if id, _, ok := redlibPostURL(rawLink, nil); ok && id == postID {
			return ""
		}
		page, err := url.Parse(pageURL)
		if err == nil && page.Scheme == linkURL.Scheme && strings.EqualFold(page.Host, linkURL.Host) && page.Path == linkURL.Path {
			return ""
		}
	}
	return linkURL.String()
}

// cleanRedlibTitle strips site and subreddit suffixes from the title.
func cleanRedlibTitle(title, subreddit string) string {
	title = sanitizer.SanitizeText(title)
	if subreddit != "" {
		for _, suffix := range []string{" : " + subreddit, " | " + subreddit} {
			title = strings.TrimSpace(strings.TrimSuffix(title, suffix))
		}
	}
	for _, suffix := range []string{" - Redlib", " : Redlib"} {
		title = strings.TrimSpace(strings.TrimSuffix(title, suffix))
	}
	return title
}

// normalizeRedlibSubreddit ensures the subreddit starts with "r/".
func normalizeRedlibSubreddit(subreddit string) string {
	subreddit = strings.Trim(strings.TrimSpace(subreddit), "/")
	if subreddit == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(subreddit), "r/") {
		return "r/" + subreddit[2:]
	}
	return "r/" + subreddit
}

// -------- helper utilities --------

func firstValue(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return sanitizer.SanitizeText(value)
		}
	}
	return ""
}

func firstSelectionText(s *goquery.Selection, selectors ...string) string {
	if s == nil {
		return ""
	}
	for _, selector := range selectors {
		if value := textutil.SelectionText(s.Find(selector).First()); value != "" {
			return value
		}
	}
	return ""
}

func firstSelectionAttr(s *goquery.Selection, attr string, selectors ...string) string {
	if s == nil {
		return ""
	}
	for _, selector := range selectors {
		if value := strings.TrimSpace(s.Find(selector).First().AttrOr(attr, "")); value != "" {
			return sanitizer.SanitizeText(value)
		}
	}
	return ""
}

type selectionFinder interface {
	Find(string) *goquery.Selection
}

func firstPageMeta(s selectionFinder, selectors ...string) string {
	for _, selector := range selectors {
		if value := strings.TrimSpace(s.Find(selector).First().AttrOr("content", "")); value != "" {
			return value
		}
	}
	return ""
}

// -------- configuration handling --------

// OptionMetadata returns the configuration options for this extractor.
func (e *RedlibExtractor) OptionMetadata() []sdk.OptionMetadata {
	text := config.SettingSchema{
		Type:        "string",
		Control:     "text",
		Collection:  "none",
		Sensitivity: "none",
		MaxLength:   256,
	}
	return []sdk.OptionMetadata{
		{
			Key:         "domains",
			Label:       "Domains",
			Description: "Override default domain list with this set of domains. They should take the form \"domain.tld\", e.g. \"redlib.example.com\".",
			Default:     []string{},
			Effect:      "runtime",
			Schema: config.SettingSchema{
				Type:        "list",
				Control:     "list",
				Collection:  "replace",
				Sensitivity: "none",
				MaxItems:    256,
				Items:       &text,
			},
		},
	}
}

// SetConfig validates and applies configuration options.
func (e *RedlibExtractor) SetConfig(c *sdk.Config) error {
	for k := range c.Options {
		switch k {
		case "domains":
		default:
			return fmt.Errorf("unknown option %q", k)
		}
	}
	for _, option := range e.OptionMetadata() {
		value, present := c.Options[option.Key]
		if !present {
			continue
		}
		normalized, message := option.Schema.ValidateValue(value)
		if message != "" {
			return config.FieldError{Path: "extractors.redlib.options." + option.Key, Code: "invalid_value", Message: message}
		}
		if option.Key == "domains" {
			for _, item := range normalized.([]any) {
				domain := item.(string)
				u, err := url.Parse("https://" + domain)
				if err != nil || domain == "" || u.Hostname() != domain || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(domain, "\\ \t\r\n") {
					return config.FieldError{Path: "extractors.redlib.options.domains", Code: "invalid_value", Message: "Use host names without a scheme, port, or path."}
				}
			}
		}
	}
	e.cfg = c
	return nil
}
