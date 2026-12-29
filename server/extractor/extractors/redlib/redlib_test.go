package redlib

import (
	"strings"
	"testing"

	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/extractor/sdk"
)

func TestSetConfigRejectsUnknownOptions(t *testing.T) {
	err := (&RedlibExtractor{}).SetConfig(&sdk.Config{
		Enable:  true,
		Options: map[string]any{"unknown": true},
	})
	if err == nil {
		t.Fatal("SetConfig accepted an unknown option")
	}
}

func TestMatchOnlyAcceptsPostPages(t *testing.T) {
	cfg := &sdk.Config{
		Enable: true,
		Options: map[string]any{
			"domains": []any{},
		},
	}
	e := &RedlibExtractor{cfg: cfg}

	tests := []struct {
		name string
		url  string
		want bool
	}{
		{name: "redlib post", url: "https://redlib.catsarch.com/r/golang/comments/18ujt6g/new_at_go_start_here/", want: true},
		{name: "redlib post with subdomain", url: "https://redlib.example.com/r/golang/comments/18ujt6g/title/", want: false},
		{name: "redlib global comments path", url: "https://redlib.catsarch.com/comments/18ujt6g/title/", want: true},
		{name: "subreddit listing", url: "https://redlib.catsarch.com/r/golang/", want: false},
		{name: "user profile", url: "https://redlib.catsarch.com/user/alice/", want: false},
		{name: "search", url: "https://redlib.catsarch.com/search/?q=golang", want: false},
		{name: "comments listing", url: "https://redlib.catsarch.com/r/golang/comments/", want: false},
		{name: "JSON response", url: "https://redlib.catsarch.com/r/golang/comments/18ujt6g/title.json", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := e.Match(&document.Document{URL: test.url})
			if got != test.want {
				t.Fatalf("Match() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestMatchExtraDomain(t *testing.T) {
	cfg := &sdk.Config{
		Enable: true,
		Options: map[string]any{
			"domains": []any{"redlib.example.com"},
		},
	}
	e := &RedlibExtractor{cfg: cfg}

	t.Run("extra domain post", func(t *testing.T) {
		got := e.Match(&document.Document{URL: "https://redlib.example.com/r/golang/comments/abc123/title/"})
		if got != true {
			t.Fatalf("Match(extra domain) = %v, want true", got)
		}
	})

	t.Run("non-extra domain post", func(t *testing.T) {
		got := e.Match(&document.Document{URL: "https://other-redlib.example.com/r/golang/comments/abc123/title/"})
		if got != false {
			t.Fatalf("Match(non-extra domain) = %v, want false", got)
		}
	})
}

func TestExtractRedlibPost(t *testing.T) {
	cfg := &sdk.Config{
		Enable: true,
		Options: map[string]any{
			"domains": []any{},
		},
	}
	postHTML := `<div class="post highlighted">
		<p class="post_header">
			<a class="post_subreddit" href="/r/golang">r/golang</a>
			<span class="dot">&bull;</span>
			<a class="post_author" href="/user/post_author">u/post_author</a>
			<span class="dot">&bull;</span>
			<span class="created" title="2026-08-12T10:00:00Z">2h ago</span>
		</p>
		<h1 class="post_title">
			<a class="post_flair" style="color:black;background:#ddd;">Discussion</a>
			A durable parser
		</h1>
		<div class="post_body">
			<p>Post <strong>body</strong>.</p>
			<p>Read the <a href="/r/golang/wiki/rules">rules</a>.</p>
			<script>alert("post")</script>
		</div>
		<div class="post_score" title="42">42</div>
	</div>`

	d := &document.Document{
		URL:  "https://redlib.catsarch.com/r/golang/comments/abc123/a_durable_parser/",
		HTML: `<html><head><title>A durable parser : r/golang</title><meta name="author" content="u/post_author"></head><body><main>` + postHTML + `</main></body></html>`,
	}

	state, err := (&RedlibExtractor{cfg: cfg}).Extract(d).Unpack()
	if err != nil {
		t.Fatalf("Extract returned an error: %v", err)
	}
	if state != sdk.ExtractorSuccess {
		t.Fatalf("Extract state = %v, want %v", state, sdk.ExtractorSuccess)
	}
	if got, want := d.Title, "A durable parser"; got != want {
		t.Fatalf("Title = %q, want %q", got, want)
	}
	for _, want := range []string{
		"Post body.",
		"rules",
	} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("indexed text is missing %q:\n%s", want, d.Text)
		}
	}
	for _, unwanted := range []string{"alert("} {
		if strings.Contains(d.Text, unwanted) {
			t.Errorf("indexed text contains %q:\n%s", unwanted, d.Text)
		}
	}
	if got, want := d.Text, "Post body.\nRead the rules.\n\nA durable parser"; !strings.HasPrefix(got, want) {
		t.Errorf("indexed text does not start with the post description: %q", got)
	}
	for key, want := range map[string]any{
		"type":        "redlib",
		"description": "Post body.\nRead the rules.",
		"author":      "post_author",
		"subreddit":   "r/golang",
		"published":   "2026-08-12T10:00:00Z",
		"score":       "42",
		"post_id":     "abc123",
		"comments":    0,
	} {
		if got := d.Metadata[key]; got != want {
			t.Errorf("Metadata[%q] = %#v, want %#v", key, got, want)
		}
	}

	// Test preview.
	preview, previewState, err := (&RedlibExtractor{cfg: cfg}).Preview(d).Unpack()
	if err != nil {
		t.Fatalf("Preview returned an error: %v", err)
	}
	if previewState != sdk.ExtractorSuccess {
		t.Fatalf("Preview state = %v, want %v", previewState, sdk.ExtractorSuccess)
	}
	for _, want := range []string{
		"A durable parser",
		`href="https://redlib.catsarch.com/r/golang/wiki/rules"`,
	} {
		if !strings.Contains(preview.Content, want) {
			t.Errorf("preview is missing %q:\n%s", want, preview.Content)
		}
	}
	for _, unwanted := range []string{"<script", "alert("} {
		if strings.Contains(preview.Content, unwanted) {
			t.Errorf("preview contains %q:\n%s", unwanted, preview.Content)
		}
	}
}

func TestExtractRedlibPostWithComments(t *testing.T) {
	cfg := &sdk.Config{
		Enable: true,
		Options: map[string]any{
			"domains": []any{},
		},
	}
	d := &document.Document{
		URL: "https://redlib.catsarch.com/r/golang/comments/abc123/a_durable_parser/",
		HTML: `<html><head><title>A durable parser : r/golang</title>
			<meta name="author" content="u/post_author">
		</head><body><main>
			<div id="column_one">
				<div class="post highlighted">
					<h1 class="post_title">A durable parser</h1>
					<div class="post_body"><p>Post body.</p></div>
					<div class="post_score" title="42">42</div>
				</div>

				<div class="thread">
					<div id="first" class="comment">
						<div class="comment_left">
							<p class="comment_score" title="10">10</p>
							<div class="line"></div>
						</div>
						<details class="comment_right" open>
							<summary class="comment_data">
								<a class="comment_author" href="/user/alice">u/alice</a>
								<a class="created" title="2026-08-12T11:00:00Z">1h ago</a>
							</summary>
							<div class="comment_body"><p>First <em>comment</em>.</p></div>
							<blockquote class="replies">
								<div id="reply" class="comment">
									<div class="comment_left">
										<p class="comment_score" title="3">3</p>
										<div class="line"></div>
									</div>
									<details class="comment_right" open>
										<summary class="comment_data">
											<a class="comment_author" href="/user/bob">u/bob</a>
											<a class="created" title="2026-08-12T12:00:00Z">30m ago</a>
										</summary>
										<div class="comment_body"><p>A nested reply with <a href="/user/bob">a profile link</a>.</p></div>
									</details>
								</div>
							</blockquote>
						</details>
					</div>
				</div>

				<div class="thread">
					<div id="last" class="comment">
						<div class="comment_left">
							<p class="comment_score" title="1">1</p>
							<div class="line"></div>
						</div>
						<details class="comment_right" open>
							<summary class="comment_data">
								<a class="comment_author" href="/user/carol">u/carol</a>
								<a class="created" title="2026-08-12T13:00:00Z">15m ago</a>
							</summary>
							<div class="comment_body"><p>Last visible comment.</p><script>alert("comment")</script></div>
						</details>
					</div>
				</div>
			</div>
		</main></body></html>`,
	}

	state, err := (&RedlibExtractor{cfg: cfg}).Extract(d).Unpack()
	if err != nil {
		t.Fatalf("Extract returned an error: %v", err)
	}
	if state != sdk.ExtractorSuccess {
		t.Fatalf("Extract state = %v, want %v", state, sdk.ExtractorSuccess)
	}
	if got, want := d.Title, "A durable parser"; got != want {
		t.Fatalf("Title = %q, want %q", got, want)
	}
	for _, want := range []string{
		"Post body.",
		"First comment.",
		"A nested reply with a profile link.",
		"Last visible comment.",
	} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("indexed text is missing %q:\n%s", want, d.Text)
		}
	}
	for _, unwanted := range []string{"alert("} {
		if strings.Contains(d.Text, unwanted) {
			t.Errorf("indexed text contains %q:\n%s", unwanted, d.Text)
		}
	}
	if strings.Count(d.Text, "A nested reply") != 1 {
		t.Fatalf("nested reply was not extracted exactly once:\n%s", d.Text)
	}
	if got, want := d.Metadata["comments"], 3; got != want {
		t.Fatalf("comment count = %#v, want %v", got, want)
	}
	for key, want := range map[string]any{
		"type":        "redlib",
		"description": "Post body.",
		"author":      "post_author",
		"subreddit":   "r/golang",
		"score":       "42",
		"post_id":     "abc123",
	} {
		if got := d.Metadata[key]; got != want {
			t.Errorf("Metadata[%q] = %#v, want %#v", key, got, want)
		}
	}

	// Test preview.
	preview, previewState, err := (&RedlibExtractor{cfg: cfg}).Preview(d).Unpack()
	if err != nil {
		t.Fatalf("Preview returned an error: %v", err)
	}
	if previewState != sdk.ExtractorSuccess {
		t.Fatalf("Preview state = %v, want %v", previewState, sdk.ExtractorSuccess)
	}
	for _, want := range []string{
		"A durable parser",
		"First <em>comment</em>.",
		"A nested reply",
		`style="margin-left: 2em"`,
	} {
		if !strings.Contains(preview.Content, want) {
			t.Errorf("preview is missing %q:\n%s", want, preview.Content)
		}
	}
	for _, unwanted := range []string{"<script", "alert("} {
		if strings.Contains(preview.Content, unwanted) {
			t.Errorf("preview contains %q:\n%s", unwanted, preview.Content)
		}
	}
}

func TestExtractContinuesWhenPostMarkupIsMissing(t *testing.T) {
	cfg := &sdk.Config{
		Enable: true,
		Options: map[string]any{
			"domains": []any{},
		},
	}
	d := &document.Document{
		URL:  "https://redlib.catsarch.com/r/golang/comments/abc123/title/",
		HTML: `<html><head><title>Redlib block page</title></head><body>blocked</body></html>`,
	}
	state, err := (&RedlibExtractor{cfg: cfg}).Extract(d).Unpack()
	if err == nil {
		t.Fatal("Extract returned no error for missing post markup")
	}
	if state != sdk.ExtractorFallback {
		t.Fatalf("Extract state = %v, want %v", state, sdk.ExtractorFallback)
	}
}

func TestExtractRejectsNonPostRedlibPage(t *testing.T) {
	cfg := &sdk.Config{
		Enable: true,
		Options: map[string]any{
			"domains": []any{},
		},
	}
	d := &document.Document{
		URL:  "https://redlib.catsarch.com/r/golang/",
		HTML: `<html><body><main><div class="post"><h1 class="post_title">Feed post</h1></div></main></body></html>`,
	}
	state, err := (&RedlibExtractor{cfg: cfg}).Extract(d).Unpack()
	if err == nil {
		t.Fatal("Extract returned no error for a subreddit listing")
	}
	if state != sdk.ExtractorFallback {
		t.Fatalf("Extract state = %v, want %v", state, sdk.ExtractorFallback)
	}
	if d.Title != "" || d.Text != "" {
		t.Fatalf("non post page was modified: %#v", d)
	}
}
