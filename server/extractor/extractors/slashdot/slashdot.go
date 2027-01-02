// SPDX-License-Identifier: AGPL-3.0-or-later

// Package slashdot extracts Slashdot story pages and their comment trees.
package slashdot

import (
	"fmt"
	stdhtml "html"
	"net/url"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/asciimoo/nogon/server/extractor/sdk"
	"github.com/asciimoo/nogon/server/extractor/textutil"
	"github.com/asciimoo/nogon/server/extractor/urlutil"
	"github.com/asciimoo/nogon/server/sanitizer"
)

var (
	slashdotAuthorPattern = regexp.MustCompile(`(?s)\bPosted\s+by\s+(.+?)(?:\s+(?:on|from)\s+|$)`)
	slashdotDatePattern   = regexp.MustCompile(`(?s)\bon\s+(.+?)\s+\(#\d+\)`)
	slashdotScorePattern  = regexp.MustCompile(`(?i)Score:\s*(-?\d+)`)
)

// SlashdotExtractor extracts a Slashdot story and every comment already present
// on its story page.
type SlashdotExtractor struct {
	sdk.ConfigSupport
}

// Keep this assertion so missing or mismatched SDK methods fail compilation.
var _ sdk.Extractor = (*SlashdotExtractor)(nil)

type slashdotPost struct {
	Title        string
	Author       string
	Published    string
	Department   string
	Source       string
	Link         string
	BodyText     string
	BodyHTML     string
	PostID       string
	CommentCount string
	Comments     []slashdotComment
}

type slashdotComment struct {
	ID        string
	Title     string
	Author    string
	Score     string
	Published string
	Text      string
	HTML      string
	Depth     int
}

// Name returns a short human-readable identifier used in log messages and as
// the YAML config key (lowercased).
func (e *SlashdotExtractor) Name() string {
	return "Slashdot"
}

// Description returns a short summary of what this extractor does.
func (e *SlashdotExtractor) Description() string {
	return "Extracts a Slashdot story and every comment already present on its story page."
}

// Capabilities declares which phases this extractor participates in.
func (e *SlashdotExtractor) Capabilities() sdk.Capabilities {
	return sdk.Capabilities{Extract: true, Preview: true}
}

// Match reports whether this extractor should handle the given document.
func (e *SlashdotExtractor) Match(d *sdk.Document) bool {
	_, ok := slashdotPostURL(d.URL)
	return ok
}

// slashdotPostURL checks whether rawURL points to a Slashdot story page and
// returns the story identifier from the URL path.
func slashdotPostURL(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host != "slashdot.org" && !strings.HasSuffix(host, ".slashdot.org") {
		return "", false
	}

	trimmedPath := strings.ToLower(strings.TrimSuffix(u.Path, "/"))
	for _, suffix := range []string{".json", ".rss", ".xml"} {
		if strings.HasSuffix(trimmedPath, suffix) {
			return "", false
		}
	}

	parts := pathParts(u.Path)
	if len(parts) >= 5 && strings.EqualFold(parts[0], "story") &&
		isDigits(parts[1]) && isDigits(parts[2]) && isDigits(parts[3]) && isDigits(parts[4]) {
		return parts[4], true
	}
	// Mobile story URLs use /story/<id>.
	if len(parts) == 2 && strings.EqualFold(parts[0], "story") && isDigits(parts[1]) {
		return parts[1], true
	}
	return "", false
}

// pathParts splits a URL path into non-empty segments.
func pathParts(path string) []string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 1 && parts[0] == "" {
		return nil
	}
	return parts
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Extract rewrites the document before it is added to the search index.
func (e *SlashdotExtractor) Extract(d *sdk.Document) sdk.ExtractResult {
	post, err := parseSlashdotPost(d)
	if err != nil {
		return sdk.ExtractFallback(err)
	}

	d.Title = post.Title
	d.Text = slashdotPostText(post)
	if d.Metadata == nil {
		d.Metadata = make(map[string]any)
	}
	d.Metadata["type"] = "slashdot"
	setMetadata(d.Metadata, "description", post.BodyText)
	setMetadata(d.Metadata, "author", post.Author)
	setMetadata(d.Metadata, "published", post.Published)
	setMetadata(d.Metadata, "department", post.Department)
	setMetadata(d.Metadata, "source", post.Source)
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
func (e *SlashdotExtractor) Preview(d *sdk.Document) sdk.PreviewResult {
	post, err := parseSlashdotPost(d)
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
	if post.Department != "" {
		parts = append(parts, "in "+stdhtml.EscapeString(post.Department))
	}
	if post.Published != "" {
		parts = append(parts, stdhtml.EscapeString(post.Published))
	}
	if post.Source != "" {
		parts = append(parts, "from "+stdhtml.EscapeString(post.Source))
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
			if comment.Title != "" {
				fmt.Fprintf(&b, "<h4>%s</h4>", stdhtml.EscapeString(comment.Title))
			}
			b.WriteString(comment.HTML)
			b.WriteString("</div>")
		}
	}

	return sdk.Previewed(sdk.PreviewResponse{Content: sanitizer.SanitizeHTML(b.String())})
}

// parseSlashdotPost extracts story and comment data from the document HTML.
func parseSlashdotPost(d *sdk.Document) (*slashdotPost, error) {
	postID, ok := slashdotPostURL(d.URL)
	if !ok {
		return nil, fmt.Errorf("not a Slashdot story page")
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(d.HTML))
	if err != nil {
		return nil, err
	}

	post := &slashdotPost{PostID: postID}
	base, _ := url.Parse(d.URL)
	article := findSlashdotStory(doc)
	if article == nil {
		return nil, fmt.Errorf("no Slashdot story found")
	}
	parseSlashdotStory(post, article, doc, base)
	post.Comments = parseSlashdotComments(doc, base)

	post.Title = firstValue(
		post.Title,
		firstPageMeta(doc, `meta[name="title"]`, `meta[property="og:title"]`, `meta[name="twitter:title"]`),
		textutil.SelectionText(doc.Find("title").First()),
	)
	post.Title = cleanSlashdotTitle(post.Title)
	post.Link = meaningfulSlashdotLink(post.Link, d.URL)

	if post.Title == "" && post.BodyText == "" && post.Link == "" && len(post.Comments) == 0 {
		return nil, fmt.Errorf("slashdot story has no content")
	}
	return post, nil
}

// findSlashdotStory locates the story container element in the document.
func findSlashdotStory(doc *goquery.Document) *goquery.Selection {
	selectors := []string{
		`article.fhitem-story`,
		`article[data-fhtype="story"]`,
		`article.article`,
		`#firehoselist article`,
		`div.fhitem-story`,
		`div[id^="firehose-"]`,
		`article`,
	}
	for _, selector := range selectors {
		candidates := doc.Find(selector)
		if candidates.Length() > 0 {
			return candidates.First()
		}
	}
	return nil
}

// parseSlashdotStory extracts story fields from the story DOM node.
func parseSlashdotStory(post *slashdotPost, article *goquery.Selection, doc *goquery.Document, base *url.URL) {
	titleSelection := article.Find(".story-title a").First()
	if titleSelection.Length() == 0 {
		titleSelection = article.Find("h1.story a").First()
	}
	post.Title = sanitizer.SanitizeText(textutil.SelectionText(titleSelection))

	byline := article.Find(".story-byline").First()
	if byline.Length() > 0 {
		if authorLink := byline.Find(`a[href*="/~"]`).First(); authorLink.Length() > 0 {
			post.Author = sanitizer.SanitizeText(textutil.SelectionText(authorLink))
		}
		bylineText := textutil.SelectionText(byline)
		if post.Author == "" {
			if match := slashdotAuthorPattern.FindStringSubmatch(bylineText); len(match) == 2 {
				post.Author = sanitizer.SanitizeText(strings.TrimSpace(match[1]))
			}
		}
		if timeSelection := byline.Find("time").First(); timeSelection.Length() > 0 {
			rawPublished := strings.TrimSpace(timeSelection.AttrOr("datetime", ""))
			if rawPublished == "" {
				rawPublished = textutil.SelectionText(timeSelection)
			}
			post.Published = cleanSlashdotPublished(rawPublished)
		}
		post.Department = sanitizer.SanitizeText(textutil.SelectionText(byline.Find(".dept-text").First()))
	}

	sourceLink := article.Find("a.story-sourcelnk").First()
	if sourceLink.Length() > 0 {
		post.Source = strings.Trim(strings.TrimSpace(textutil.SelectionText(sourceLink)), "() ")
		post.Link = urlutil.ResolveURL(base, strings.TrimSpace(sourceLink.AttrOr("href", "")))
	}

	body := article.Find("div.body div.p").First()
	if body.Length() == 0 {
		body = article.Find("div.body").First()
	}
	if body.Length() > 0 {
		post.BodyText = textutil.SelectionText(body)
		urlutil.RewriteURLs(body, base)
		post.BodyHTML, _ = body.Html()
	}
}

// parseSlashdotComments extracts all visible comments from the document.
func parseSlashdotComments(doc *goquery.Document, base *url.URL) []slashdotComment {
	root := doc.Find("#commentlisting").First()
	if root.Length() == 0 {
		return nil
	}
	var comments []slashdotComment
	root.ChildrenFiltered("li.comment").Each(func(_ int, node *goquery.Selection) {
		parseSlashdotCommentTree(node, base, 0, &comments)
	})
	return comments
}

// parseSlashdotCommentTree extracts one comment and recursively walks its replies.
func parseSlashdotCommentTree(root *goquery.Selection, base *url.URL, depth int, comments *[]slashdotComment) {
	if root.Length() == 0 {
		return
	}

	comment := slashdotComment{
		ID:    slashdotCommentID(root),
		Depth: depth,
	}

	cw := root.ChildrenFiltered("div.cw").First()
	if cw.Length() > 0 {
		titleLink := cw.Find(`.commentTop .title a[id^="comment_link_"]`).First()
		if titleLink.Length() == 0 {
			titleLink = cw.Find(`.commentTop .title a`).First()
		}
		comment.Title = sanitizer.SanitizeText(textutil.SelectionText(titleLink))

		comment.Score = parseSlashdotScore(cw.Find("span.score").First())

		authorLink := cw.Find(`.details .by a[href*="/~"]`).First()
		if authorLink.Length() > 0 {
			comment.Author = sanitizer.SanitizeText(textutil.SelectionText(authorLink))
		}
		if comment.Author == "" {
			rawAuthor := textutil.SelectionText(cw.Find(".details .by").First())
			rawAuthor = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawAuthor), "by "))
			if index := strings.IndexByte(rawAuthor, '('); index >= 0 {
				rawAuthor = strings.TrimSpace(rawAuthor[:index])
			}
			comment.Author = sanitizer.SanitizeText(rawAuthor)
		}

		comment.Published = parseSlashdotCommentDate(cw.Find(".otherdetails").First())

		body := cw.Find(`div.commentBody div[id^="comment_body_"]`).First()
		if body.Length() == 0 {
			body = cw.Find("div.commentBody").First()
		}
		if body.Length() > 0 {
			comment.Text = textutil.SelectionText(body)
			urlutil.RewriteURLs(body, base)
			comment.HTML, _ = body.Html()
		}
	}

	if comment.Text != "" || comment.Author != "" || comment.Title != "" {
		*comments = append(*comments, comment)
	}

	root.ChildrenFiltered(`ul[id^="commtree_"]`).ChildrenFiltered("li.comment").Each(func(_ int, reply *goquery.Selection) {
		parseSlashdotCommentTree(reply, base, depth+1, comments)
	})
}

func slashdotCommentID(root *goquery.Selection) string {
	id := strings.TrimSpace(root.AttrOr("id", ""))
	if strings.HasPrefix(id, "tree_") {
		return strings.TrimPrefix(id, "tree_")
	}
	if id != "" {
		return id
	}
	href := strings.TrimSpace(root.Find(`a[id^="comment_link_"]`).First().AttrOr("href", ""))
	if href != "" {
		if linkURL, err := url.Parse(href); err == nil {
			if cid := strings.TrimSpace(linkURL.Query().Get("cid")); cid != "" {
				return cid
			}
		}
	}
	return ""
}

func parseSlashdotScore(score *goquery.Selection) string {
	if score == nil || score.Length() == 0 {
		return ""
	}
	raw := textutil.SelectionText(score)
	if match := slashdotScorePattern.FindStringSubmatch(raw); len(match) == 2 {
		return sanitizer.SanitizeText(strings.TrimSpace(match[1]))
	}
	raw = strings.Trim(strings.TrimSpace(raw), "() ")
	if isSignedDigits(raw) {
		return sanitizer.SanitizeText(raw)
	}
	return ""
}

func isSignedDigits(value string) bool {
	if strings.HasPrefix(value, "-") {
		value = strings.TrimPrefix(value, "-")
	}
	return isDigits(value)
}

func parseSlashdotCommentDate(other *goquery.Selection) string {
	if other == nil || other.Length() == 0 {
		return ""
	}
	raw := textutil.SelectionText(other)
	if match := slashdotDatePattern.FindStringSubmatch(raw); len(match) == 2 {
		return sanitizer.SanitizeText(strings.TrimSpace(match[1]))
	}
	if index := strings.Index(raw, " (#"); index >= 0 {
		raw = raw[:index]
	}
	if index := strings.IndexByte(raw, '\n'); index >= 0 {
		raw = raw[:index]
	}
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSpace(strings.TrimPrefix(raw, "on "))
	return sanitizer.SanitizeText(raw)
}

// slashdotPostText formats the story as plain text for indexing.
func slashdotPostText(post *slashdotPost) string {
	var b strings.Builder
	// Lead with the parent post body so search result snippets show the post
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
	if post.Department != "" {
		b.WriteString("\ndepartment: ")
		b.WriteString(post.Department)
	}
	if post.Published != "" {
		b.WriteString("\npublished: ")
		b.WriteString(post.Published)
	}
	if post.Source != "" {
		b.WriteString("\nsource: ")
		b.WriteString(post.Source)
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
			if comment.Published != "" {
				b.WriteString(" ")
				b.WriteString(comment.Published)
			}
			if comment.Title != "" {
				b.WriteString("\n")
				b.WriteString(indent)
				b.WriteString(comment.Title)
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

// meaningfulSlashdotLink returns the linked URL if it differs from the page itself.
func meaningfulSlashdotLink(rawLink, pageURL string) string {
	rawLink = strings.TrimSpace(rawLink)
	if rawLink == "" {
		return ""
	}
	linkURL, err := url.Parse(rawLink)
	if err != nil || (linkURL.Scheme != "http" && linkURL.Scheme != "https") {
		return ""
	}
	if pageURL != "" {
		page, err := url.Parse(pageURL)
		if err == nil && strings.EqualFold(page.Host, linkURL.Host) && page.Path == linkURL.Path {
			return ""
		}
	}
	return linkURL.String()
}

// cleanSlashdotTitle strips site suffixes from the title.
func cleanSlashdotTitle(title string) string {
	title = sanitizer.SanitizeText(title)
	for _, suffix := range []string{" - Slashdot", " : Slashdot", " | Slashdot"} {
		title = strings.TrimSpace(strings.TrimSuffix(title, suffix))
	}
	return title
}

func cleanSlashdotPublished(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 3 && strings.EqualFold(raw[:3], "on ") {
		raw = strings.TrimSpace(raw[3:])
	}
	return sanitizer.SanitizeText(raw)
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
