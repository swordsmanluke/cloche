package web

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

// renderMarkdown turns the markdown of a question detail or option
// description into HTML. It is deliberately small and safe: all text is
// escaped first, raw HTML is never passed through, links are http(s) only,
// and an image is shown only when attachment resolves its name to a stored
// attachment (so rendering never makes a network request).
func renderMarkdown(src string, attachment func(name string) (url string, ok bool)) template.HTML {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var b strings.Builder
	var para []string
	flush := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + renderInline(strings.Join(para, " "), attachment) + "</p>")
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trim := strings.TrimSpace(line)
		switch {
		case trim == "":
			flush()
		case strings.HasPrefix(trim, "```"):
			flush()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, lines[i])
			}
			b.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>")
		case headingRe.MatchString(trim):
			flush()
			m := headingRe.FindStringSubmatch(trim)
			b.WriteString("<p><strong>" + renderInline(m[2], attachment) + "</strong></p>")
		case bulletRe.MatchString(trim) || numberRe.MatchString(trim):
			flush()
			re, tag := bulletRe, "ul"
			if numberRe.MatchString(trim) {
				re, tag = numberRe, "ol"
			}
			b.WriteString("<" + tag + ">")
			for ; i < len(lines) && re.MatchString(strings.TrimSpace(lines[i])); i++ {
				item := re.FindStringSubmatch(strings.TrimSpace(lines[i]))[1]
				b.WriteString("<li>" + renderInline(item, attachment) + "</li>")
			}
			i--
			b.WriteString("</" + tag + ">")
		default:
			para = append(para, trim)
		}
	}
	flush()
	return template.HTML(b.String())
}

var (
	headingRe = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	bulletRe  = regexp.MustCompile(`^[-*]\s+(.*)$`)
	numberRe  = regexp.MustCompile(`^\d+[.)]\s+(.*)$`)
	imageRe   = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)\)`)
	linkRe    = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	codeRe    = regexp.MustCompile("`([^`]+)`")
	boldRe    = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	emRe      = regexp.MustCompile(`\*([^*]+)\*`)
)

// renderInline handles the span-level syntax of one block. Code spans and
// images/links are lifted out into placeholders first so that emphasis
// cannot reach into them.
func renderInline(s string, attachment func(string) (string, bool)) string {
	var held []string
	hold := func(h string) string {
		held = append(held, h)
		return "\x00" + string(rune('A'+len(held)-1)) + "\x00"
	}
	s = strings.ReplaceAll(s, "\x00", "")
	s = codeRe.ReplaceAllStringFunc(s, func(m string) string {
		return hold("<code>" + html.EscapeString(codeRe.FindStringSubmatch(m)[1]) + "</code>")
	})
	s = imageRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := imageRe.FindStringSubmatch(m)
		u, ok := attachment(sub[2])
		if !ok {
			return hold(html.EscapeString(sub[1]))
		}
		return hold(`<img src="` + html.EscapeString(u) + `" alt="` + html.EscapeString(sub[1]) + `" class="mail-img">`)
	})
	s = linkRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := linkRe.FindStringSubmatch(m)
		if !strings.HasPrefix(sub[2], "http://") && !strings.HasPrefix(sub[2], "https://") {
			return hold(html.EscapeString(sub[1]))
		}
		return hold(`<a href="` + html.EscapeString(sub[2]) + `" rel="noopener noreferrer">` + html.EscapeString(sub[1]) + `</a>`)
	})
	s = html.EscapeString(s)
	s = boldRe.ReplaceAllString(s, "<strong>$1</strong>")
	s = emRe.ReplaceAllString(s, "<em>$1</em>")
	for i, h := range held {
		s = strings.Replace(s, "\x00"+string(rune('A'+i))+"\x00", h, 1)
	}
	return s
}
