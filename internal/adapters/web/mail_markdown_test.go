package web

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func attURL(name string) (string, bool) {
	if name == "shot.png" {
		return "/mail-files/m1/shot.png", true
	}
	return "", false
}

func TestRenderMarkdown_BasicsAndEscaping(t *testing.T) {
	out := string(renderMarkdown("Some *emphasis* and **bold** and `code`.\n\n- one\n- two\n\n<script>alert(1)</script>", attURL))
	assert.Contains(t, out, "<em>emphasis</em>")
	assert.Contains(t, out, "<strong>bold</strong>")
	assert.Contains(t, out, "<code>code</code>")
	assert.Contains(t, out, "<ul><li>one</li><li>two</li></ul>")
	assert.NotContains(t, out, "<script>")
	assert.Contains(t, out, "&lt;script&gt;")
}

func TestRenderMarkdown_Images(t *testing.T) {
	out := string(renderMarkdown("![the shot](shot.png)", attURL))
	assert.Contains(t, out, `<img src="/mail-files/m1/shot.png" alt="the shot"`)
	// An image that is not an attachment never becomes a network request.
	out = string(renderMarkdown("![x](http://evil.example/p.png)", attURL))
	assert.NotContains(t, out, "<img")
}

func TestRenderMarkdown_LinksAreSafe(t *testing.T) {
	out := string(renderMarkdown("[ok](https://example.com/a?b=1&c=2) [bad](javascript:alert(1))", attURL))
	assert.Contains(t, out, `<a href="https://example.com/a?b=1&amp;c=2" rel="noopener noreferrer">ok</a>`)
	assert.NotContains(t, out, "javascript:")
	assert.False(t, strings.Contains(out, `href="javascript`))
}

func TestRenderMarkdown_FencedCodeAndNumbered(t *testing.T) {
	out := string(renderMarkdown("```\na <b> c\n```\n\n1. x\n2. y", attURL))
	assert.Contains(t, out, "<pre><code>a &lt;b&gt; c</code></pre>")
	assert.Contains(t, out, "<ol><li>x</li><li>y</li></ol>")
}

func TestRenderMarkdown_CodeSpanInLinkText(t *testing.T) {
	out := string(renderMarkdown("[`foo`](https://x)", attURL))
	assert.NotContains(t, out, "\x00")
	assert.Contains(t, out, `<a href="https://x" rel="noopener noreferrer"><code>foo</code></a>`)
}

func TestRenderMarkdown_CodeSpanInImageAlt(t *testing.T) {
	out := string(renderMarkdown("![a `foo` b](shot.png)", attURL))
	assert.NotContains(t, out, "\x00")
	assert.Contains(t, out, `alt="a foo b"`)
	assert.NotContains(t, out, "&lt;code&gt;")
}
