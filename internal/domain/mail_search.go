package domain

import "strings"

// MailHit is one search result: a thread's first message with the replies that
// follow it, and, in a Q&A mailbox, the questions and answers each carries.
type MailHit struct {
	Message MailMessage
	Replies []MailMessage
}

// searchText is the text of a message that search looks at: subject and body,
// question text and answer text (D19). Attachments are files named by a
// question's Attach field; their contents are never read here.
func (m MailMessage) searchText() string {
	parts := []string{m.Subject, m.Body}
	if q := m.Questions; q != nil {
		parts = append(parts, q.Title, q.Context)
		for _, qu := range q.Questions {
			parts = append(parts, qu.Prompt, qu.Detail)
			for _, o := range qu.Options {
				parts = append(parts, o.Label, o.Description)
			}
		}
	}
	for _, a := range m.Answers {
		parts = append(parts, a.Prompt, a.Other, a.Text)
		parts = append(parts, a.Selected...)
	}
	return strings.ToLower(strings.Join(parts, "\n"))
}

// SearchMail returns the threads of msgs (one mailbox's messages, oldest
// first) that contain every word of query, case-insensitively, across the
// whole thread: an original and its replies match together. It reads nothing
// but its arguments, so searching cannot change read state. An empty query
// matches nothing.
func SearchMail(msgs []MailMessage, query string) []MailHit {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return nil
	}
	byID := make(map[string]MailMessage, len(msgs))
	isReply := map[string]bool{}
	for _, m := range msgs {
		byID[m.ID] = m
		if m.ReplyID != "" {
			isReply[m.ReplyID] = true
		}
	}
	var hits []MailHit
	for _, m := range msgs {
		if isReply[m.ID] || m.CopyOf != "" {
			continue
		}
		hit := MailHit{Message: m}
		text := m.searchText()
		seen := map[string]bool{m.ID: true}
		for next := m.ReplyID; next != "" && !seen[next]; {
			r, ok := byID[next]
			if !ok {
				break
			}
			seen[next] = true
			hit.Replies = append(hit.Replies, r)
			text += "\n" + r.searchText()
			next = r.ReplyID
		}
		match := true
		for _, t := range terms {
			if !strings.Contains(text, t) {
				match = false
				break
			}
		}
		if match {
			hits = append(hits, hit)
		}
	}
	return hits
}

// ReadableMailboxes lists, by name, the mailboxes a step of a workflow with
// this mail block may read: its project mailbox plus those listed under read.
// It is the set MailAccess allows for MailRead.
func ReadableMailboxes(cfg MailConfig, projectMailbox string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range append([]string{projectMailbox}, cfg.Read...) {
		n = MailName(n)
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}
