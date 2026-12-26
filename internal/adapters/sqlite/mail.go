package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

var _ ports.MailStore = (*Store)(nil)

// migrateMail creates the mail tables. Address uniqueness is a PRIMARY KEY, so
// the database cannot hold two owners for one address. No foreign key cascades
// and nothing here deletes a row except DeleteMessage.
func migrateMail(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS mailboxes (
			name TEXT PRIMARY KEY,
			type TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS mailbox_addresses (
			address TEXT PRIMARY KEY,
			mailbox TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_mailbox_addresses_mailbox ON mailbox_addresses (mailbox)`,
		`CREATE TABLE IF NOT EXISTS mail_messages (
			seq           INTEGER PRIMARY KEY AUTOINCREMENT,
			id            TEXT NOT NULL UNIQUE,
			thread        TEXT NOT NULL,
			address       TEXT NOT NULL,
			human         TEXT NOT NULL DEFAULT '',
			project       TEXT NOT NULL DEFAULT '',
			task          TEXT NOT NULL DEFAULT '',
			run           TEXT NOT NULL DEFAULT '',
			step          TEXT NOT NULL DEFAULT '',
			subject       TEXT NOT NULL DEFAULT '',
			body          TEXT NOT NULL DEFAULT '',
			expects_reply INTEGER NOT NULL DEFAULT 0,
			sent_at       TEXT NOT NULL,
			read_at       TEXT NOT NULL DEFAULT '',
			reply_to      TEXT NOT NULL DEFAULT '',
			questions     TEXT NOT NULL DEFAULT '',
			answers       TEXT NOT NULL DEFAULT '',
			answered_at   TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS mail_attachments (
			message_id TEXT NOT NULL,
			pos        INTEGER NOT NULL,
			name       TEXT NOT NULL,
			size       INTEGER NOT NULL,
			ref        TEXT NOT NULL,
			PRIMARY KEY (message_id, pos)
		)`,
		// A task's address (D24, D25): one per (project, task), minted by the
		// daemon. The address is also a row of mailbox_addresses pointing at the
		// agents mailbox, so every query by mailbox covers it.
		`CREATE TABLE IF NOT EXISTS mail_task_addresses (
			address     TEXT PRIMARY KEY,
			project_dir TEXT NOT NULL,
			task_id     TEXT NOT NULL,
			UNIQUE (project_dir, task_id)
		)`,
		// The reserved mailbox of task addresses; the daemon creates it when missing.
		`INSERT OR IGNORE INTO mailboxes (name, type) VALUES ('` + domain.AgentsMailbox + `', 'general')`,
		`CREATE INDEX IF NOT EXISTS idx_mail_messages_address ON mail_messages (address, read_at)`,
		`CREATE INDEX IF NOT EXISTS idx_mail_messages_thread ON mail_messages (thread)`,
		// A message has at most one reply.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_mail_messages_reply_to ON mail_messages (reply_to) WHERE reply_to <> ''`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("mail migration: %w", err)
		}
	}
	// Question columns came later: a message from before them reads as a
	// plain message with no answers.
	for _, col := range []string{"questions", "answers", "answered_at", "sender_address", "copy_of"} {
		_, err := db.Exec(`ALTER TABLE mail_messages ADD COLUMN ` + col + ` TEXT NOT NULL DEFAULT ''`)
		if err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return fmt.Errorf("mail migration: %w", err)
		}
	}
	return nil
}

const mailTimeFmt = time.RFC3339Nano

func (s *Store) mailTime() time.Time {
	if s.mailNow != nil {
		return s.mailNow().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) mailID() string {
	if s.mailNewID != nil {
		return s.mailNewID()
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "msg-" + hex.EncodeToString(b)
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// CreateMailbox implements ports.MailStore. The mailbox and all its addresses
// are written in one transaction.
func (s *Store) CreateMailbox(ctx context.Context, mb domain.Mailbox) (err error) {
	defer func() {
		if err == nil {
			s.mailChanged()
		}
	}()
	if err := mb.Validate(); err != nil {
		return err
	}
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO mailboxes (name, type) VALUES (?, ?)`, mb.Name, string(mb.Type)); err != nil {
		if isUnique(err) {
			return fmt.Errorf("mailbox %q: %w", mb.Name, ports.ErrMailExists)
		}
		return err
	}
	for _, a := range mb.Addresses {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mailbox_addresses (address, mailbox) VALUES (?, ?)`, a, mb.Name); err != nil {
			if isUnique(err) {
				return fmt.Errorf("address %q: %w", a, ports.ErrMailExists)
			}
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) loadMailbox(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, name string) (domain.Mailbox, error) {
	mb := domain.Mailbox{Name: name}
	var typ string
	err := q.QueryRowContext(ctx, `SELECT type FROM mailboxes WHERE name = ?`, name).Scan(&typ)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Mailbox{}, fmt.Errorf("mailbox %q: %w", name, ports.ErrMailNotFound)
	}
	if err != nil {
		return domain.Mailbox{}, err
	}
	mb.Type = domain.MailboxType(typ)
	rows, err := q.QueryContext(ctx, `SELECT address FROM mailbox_addresses WHERE mailbox = ? ORDER BY address`, name)
	if err != nil {
		return domain.Mailbox{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return domain.Mailbox{}, err
		}
		if domain.IsTaskAddress(a) {
			continue // D26: task addresses are not listed
		}
		mb.Addresses = append(mb.Addresses, a)
	}
	return mb, rows.Err()
}

// GetMailbox implements ports.MailStore.
func (s *Store) GetMailbox(ctx context.Context, name string) (domain.Mailbox, error) {
	return s.loadMailbox(ctx, s.read, name)
}

// ListMailboxes implements ports.MailStore.
func (s *Store) ListMailboxes(ctx context.Context) ([]domain.Mailbox, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT name FROM mailboxes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []domain.Mailbox
	for _, n := range names {
		mb, err := s.loadMailbox(ctx, s.read, n)
		if err != nil {
			return nil, err
		}
		out = append(out, mb)
	}
	return out, nil
}

// mailScope turns a mailbox name, or a task address, into the WHERE clause
// that selects its messages. A task address selects only that task's mail. An
// unknown target wraps ErrMailNotFound.
func (s *Store) mailScope(ctx context.Context, q mailQuerier, target string) (where string, arg string, err error) {
	if a, ok := domain.ParseTaskAddress(target); ok {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM mail_task_addresses WHERE address = ?`, string(a)).Scan(&n); err != nil {
			return "", "", err
		}
		if n == 0 {
			return "", "", fmt.Errorf("address %q: %w", target, ports.ErrMailNotFound)
		}
		return `address = ?`, string(a), nil
	}
	if _, err := s.loadMailbox(ctx, q, target); err != nil {
		return "", "", err
	}
	return `address IN (SELECT address FROM mailbox_addresses WHERE mailbox = ?)`, target, nil
}

// ListMessages implements ports.MailStore.
func (s *Store) ListMessages(ctx context.Context, mailbox string) ([]domain.MailMessage, error) {
	where, arg, err := s.mailScope(ctx, s.read, mailbox)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT `+mailCols+` FROM mail_messages m
		WHERE `+where+` ORDER BY m.seq`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MailMessage
	for rows.Next() {
		m, err := scanMail(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Attachments, err = loadAttachments(ctx, s.read, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ResolveAddress implements ports.MailStore.
func (s *Store) ResolveAddress(ctx context.Context, address string) (domain.Mailbox, error) {
	var name string
	err := s.read.QueryRowContext(ctx, `SELECT mailbox FROM mailbox_addresses WHERE address = ?`, address).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Mailbox{}, fmt.Errorf("address %q: %w", address, ports.ErrMailNotFound)
	}
	if err != nil {
		return domain.Mailbox{}, err
	}
	return s.loadMailbox(ctx, s.read, name)
}

const mailCols = `m.id, m.thread, m.address, m.human, m.project, m.task, m.run, m.step, m.sender_address,
	m.subject, m.body, m.expects_reply, m.sent_at, m.read_at,
	m.questions, m.answers, m.answered_at,
	COALESCE((SELECT r.id FROM mail_messages r WHERE r.reply_to = m.id), ''), m.copy_of`

type rowScanner interface{ Scan(...any) error }

func scanMail(r rowScanner) (domain.MailMessage, error) {
	var m domain.MailMessage
	var sent, read, questions, answers, answered string
	var expects int
	if err := r.Scan(&m.ID, &m.Thread, &m.Address, &m.Sender.Human, &m.Sender.Project, &m.Sender.Task,
		&m.Sender.Run, &m.Sender.Step, &m.Sender.Address, &m.Subject, &m.Body, &expects, &sent, &read, &questions, &answers, &answered, &m.ReplyID, &m.CopyOf); err != nil {
		return m, err
	}
	m.ExpectsReply = expects != 0
	var err error
	if m.SentAt, err = time.Parse(mailTimeFmt, sent); err != nil {
		return m, err
	}
	if read != "" {
		if m.ReadAt, err = time.Parse(mailTimeFmt, read); err != nil {
			return m, err
		}
	}
	if questions != "" {
		m.Questions = new(domain.QuestionBatch)
		if err := json.Unmarshal([]byte(questions), m.Questions); err != nil {
			return m, fmt.Errorf("message %s questions: %w", m.ID, err)
		}
	}
	if answers != "" {
		if err := json.Unmarshal([]byte(answers), &m.Answers); err != nil {
			return m, fmt.Errorf("message %s answers: %w", m.ID, err)
		}
	}
	if answered != "" {
		if m.AnsweredAt, err = time.Parse(mailTimeFmt, answered); err != nil {
			return m, err
		}
	}
	return m, nil
}

type mailQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func loadAttachments(ctx context.Context, q mailQuerier, id string) ([]domain.MailAttachment, error) {
	rows, err := q.QueryContext(ctx, `SELECT name, size, ref FROM mail_attachments WHERE message_id = ? ORDER BY pos`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MailAttachment
	for rows.Next() {
		var a domain.MailAttachment
		if err := rows.Scan(&a.Name, &a.Size, &a.Ref); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func getMail(ctx context.Context, q mailQuerier, id string) (domain.MailMessage, error) {
	m, err := scanMail(q.QueryRowContext(ctx, `SELECT `+mailCols+` FROM mail_messages m WHERE m.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.MailMessage{}, fmt.Errorf("message %q: %w", id, ports.ErrMailNotFound)
	}
	if err != nil {
		return m, err
	}
	m.Attachments, err = loadAttachments(ctx, q, id)
	return m, err
}

// GetMessage implements ports.MailStore.
func (s *Store) GetMessage(ctx context.Context, id string) (domain.MailMessage, error) {
	return getMail(ctx, s.read, id)
}

func (s *Store) insertMail(ctx context.Context, tx *sql.Tx, m domain.MailMessage, replyTo string) error {
	exp := 0
	if m.ExpectsReply {
		exp = 1
	}
	questions := ""
	if m.Questions != nil {
		raw, err := json.Marshal(m.Questions)
		if err != nil {
			return err
		}
		questions = string(raw)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO mail_messages
		(id, thread, address, human, project, task, run, step, sender_address, subject, body, expects_reply, sent_at, read_at, reply_to, questions, copy_of)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,'',?,?,?)`,
		m.ID, m.Thread, m.Address, m.Sender.Human, m.Sender.Project, m.Sender.Task, m.Sender.Run, m.Sender.Step, m.Sender.Address,
		m.Subject, m.Body, exp, m.SentAt.Format(mailTimeFmt), replyTo, questions, m.CopyOf)
	if err != nil {
		return err
	}
	for i, a := range m.Attachments {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_attachments (message_id, pos, name, size, ref) VALUES (?,?,?,?,?)`,
			m.ID, i, a.Name, a.Size, a.Ref); err != nil {
			return err
		}
	}
	return nil
}

// SendMessage implements ports.MailStore.
func (s *Store) SendMessage(ctx context.Context, address string, sender domain.Sender, subject, body string, expectsReply bool, questions *domain.QuestionBatch, attachments ...domain.MailAttachment) (_ domain.MailMessage, err error) {
	defer func() {
		if err == nil {
			s.mailChanged()
		}
	}()
	if err := sender.Validate(); err != nil {
		return domain.MailMessage{}, err
	}
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return domain.MailMessage{}, err
	}
	defer tx.Rollback()
	var mailbox string
	err = tx.QueryRowContext(ctx, `SELECT mailbox FROM mailbox_addresses WHERE address = ?`, address).Scan(&mailbox)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.MailMessage{}, fmt.Errorf("address %q: %w", address, ports.ErrMailNotFound)
	}
	if err != nil {
		return domain.MailMessage{}, err
	}
	mb, err := s.loadMailbox(ctx, tx, mailbox)
	if err != nil {
		return domain.MailMessage{}, err
	}
	if err := domain.CheckMessageForMailbox(mb.Type, questions); err != nil {
		return domain.MailMessage{}, fmt.Errorf("address %q: %v: %w", address, err, ports.ErrMailInvalid)
	}
	id := s.mailID()
	m := domain.MailMessage{ID: id, Thread: id, Address: address, Sender: sender, Subject: subject,
		Body: body, ExpectsReply: expectsReply, SentAt: s.mailTime(), Attachments: attachments}
	if questions != nil {
		if err := questions.Validate(); err != nil {
			return domain.MailMessage{}, fmt.Errorf("%v: %w", err, ports.ErrMailInvalid)
		}
		b := questions.WithQuestionIDs(id)
		m.Questions = &b
	}
	if err := s.insertMail(ctx, tx, m, ""); err != nil {
		return domain.MailMessage{}, err
	}
	return m, tx.Commit()
}

// AnswerMessage implements ports.MailStore. Read state is left alone.
func (s *Store) AnswerMessage(ctx context.Context, id string, answers []domain.Answer) (_ domain.MailMessage, err error) {
	defer func() {
		if err == nil {
			s.mailChanged()
		}
	}()
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return domain.MailMessage{}, err
	}
	defer tx.Rollback()
	m, err := getMail(ctx, tx, id)
	if err != nil {
		return domain.MailMessage{}, err
	}
	if m.Questions == nil {
		return domain.MailMessage{}, fmt.Errorf("message %q has no question batch: %w", id, ports.ErrMailNotFound)
	}
	if m.Answered() {
		return domain.MailMessage{}, fmt.Errorf("message %q is already answered: %w", id, ports.ErrMailExists)
	}
	ordered, err := domain.ValidateAnswers(*m.Questions, answers)
	if err != nil {
		return domain.MailMessage{}, fmt.Errorf("%v: %w", err, ports.ErrMailInvalid)
	}
	raw, err := json.Marshal(ordered)
	if err != nil {
		return domain.MailMessage{}, err
	}
	at := s.mailTime()
	if _, err := tx.ExecContext(ctx, `UPDATE mail_messages SET answers = ?, answered_at = ? WHERE id = ?`,
		string(raw), at.Format(mailTimeFmt), id); err != nil {
		return domain.MailMessage{}, err
	}
	m.Answers, m.AnsweredAt = ordered, at
	// A question sent by a step: deliver the answers to its task address, in the
	// same thread. The delivered message carries them in structured form; the
	// question keeps the one recorded copy that search finds (D19).
	if m.Sender.Address != "" {
		subject, body := domain.AnswerDelivery(m)
		d := domain.MailMessage{ID: s.mailID(), Thread: m.Thread, Address: m.Sender.Address,
			Sender: domain.Sender{Human: answerAuthor(ordered)}, Subject: subject, Body: body, SentAt: at, CopyOf: m.ID}
		if err := s.insertMail(ctx, tx, d, ""); err != nil {
			return domain.MailMessage{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mail_messages SET answers = ? WHERE id = ?`, string(raw), d.ID); err != nil {
			return domain.MailMessage{}, err
		}
	}
	return m, tx.Commit()
}

// ReplyToMessage implements ports.MailStore.
func (s *Store) ReplyToMessage(ctx context.Context, toID string, sender domain.Sender, subject, body string, expectsReply bool) (_ domain.MailMessage, err error) {
	defer func() {
		if err == nil {
			s.mailChanged()
		}
	}()
	if err := sender.Validate(); err != nil {
		return domain.MailMessage{}, err
	}
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return domain.MailMessage{}, err
	}
	defer tx.Rollback()
	orig, err := getMail(ctx, tx, toID)
	if err != nil {
		return domain.MailMessage{}, err
	}
	if orig.ReplyID != "" {
		return domain.MailMessage{}, fmt.Errorf("message %q: %w", toID, ports.ErrMailAlreadyReplied)
	}
	var mailbox string
	if err := tx.QueryRowContext(ctx, `SELECT mailbox FROM mailbox_addresses WHERE address = ?`, orig.Address).Scan(&mailbox); err != nil {
		return domain.MailMessage{}, err
	}
	mb, err := s.loadMailbox(ctx, tx, mailbox)
	if err != nil {
		return domain.MailMessage{}, err
	}
	if mb.Type == domain.MailboxQA {
		return domain.MailMessage{}, fmt.Errorf("message %q is in qa mailbox %q, which takes only question batches: use `cloche mail answer` instead: %w", toID, mailbox, ports.ErrMailInvalid)
	}
	if subject == "" {
		subject = orig.Subject
		if !strings.HasPrefix(subject, "Re: ") {
			subject = "Re: " + subject
		}
	}
	// A step's reply goes to the original sender's task address (D28), when
	// the sender has one; otherwise it stays at the address it answers.
	to := orig.Address
	if sender.Address != "" && orig.Sender.Address != "" {
		to = orig.Sender.Address
	} else if sender.Address != "" && orig.Address == sender.Address {
		// The original is a human's message to the step's own task address:
		// there is no address to send the reply to but the step's own, where
		// the human would never see it.
		return domain.MailMessage{}, fmt.Errorf("message %q was sent by a person to this task's own address, so a reply cannot be delivered to them; send it to a mailbox instead: %w", toID, ports.ErrMailInvalid)
	}
	m := domain.MailMessage{ID: s.mailID(), Thread: orig.Thread, Address: to, Sender: sender,
		Subject: subject, Body: body, ExpectsReply: expectsReply, SentAt: s.mailTime()}
	if err := s.insertMail(ctx, tx, m, toID); err != nil {
		if isUnique(err) {
			return domain.MailMessage{}, fmt.Errorf("message %q: %w", toID, ports.ErrMailAlreadyReplied)
		}
		return domain.MailMessage{}, err
	}
	// A human's reply to a step's message is also delivered to that step's task
	// address, in the same thread. (A step's reply was routed there above.)
	if sender.Human != "" && orig.Sender.Address != "" {
		d := domain.MailMessage{ID: s.mailID(), Thread: orig.Thread, Address: orig.Sender.Address, Sender: sender,
			Subject: subject, Body: body, ExpectsReply: expectsReply, SentAt: m.SentAt, CopyOf: m.ID}
		if err := s.insertMail(ctx, tx, d, ""); err != nil {
			return domain.MailMessage{}, err
		}
	}
	return m, tx.Commit()
}

// ReadMailbox implements ports.MailStore. The mark and the fetch of unread
// messages is one UPDATE ... RETURNING inside a transaction on the single
// write connection, so two readers can never receive the same message.
func (s *Store) ReadMailbox(ctx context.Context, mailbox string) (out []domain.MailMessage, err error) {
	// A check that finds nothing unread changes nothing: no notification.
	defer func() {
		if err == nil && len(out) > 0 {
			s.mailChanged()
		}
	}()
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	where, arg, err := s.mailScope(ctx, tx, mailbox)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `UPDATE mail_messages SET read_at = ?
		WHERE read_at = '' AND `+where+`
		RETURNING seq, id`, s.mailTime().Format(mailTimeFmt), arg)
	if err != nil {
		return nil, err
	}
	type marked struct {
		seq int64
		id  string
	}
	var got []marked
	for rows.Next() {
		var mk marked
		if err := rows.Scan(&mk.seq, &mk.id); err != nil {
			rows.Close()
			return nil, err
		}
		got = append(got, mk)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	sort.Slice(got, func(i, j int) bool { return got[i].seq < got[j].seq })
	for _, mk := range got {
		m, err := getMail(ctx, tx, mk.id)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// MarkRead implements ports.MailStore.
func (s *Store) MarkRead(ctx context.Context, id string) (err error) {
	defer func() {
		if err == nil {
			s.mailChanged()
		}
	}()
	res, err := s.write.ExecContext(ctx, `UPDATE mail_messages SET read_at = ? WHERE id = ? AND read_at = ''`,
		s.mailTime().Format(mailTimeFmt), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		return nil
	}
	var c int
	if err := s.write.QueryRowContext(ctx, `SELECT COUNT(*) FROM mail_messages WHERE id = ?`, id).Scan(&c); err != nil {
		return err
	}
	if c == 0 {
		return fmt.Errorf("message %q: %w", id, ports.ErrMailNotFound)
	}
	return nil
}

// MarkUnread implements ports.MailStore.
func (s *Store) MarkUnread(ctx context.Context, id string) (err error) {
	defer func() {
		if err == nil {
			s.mailChanged()
		}
	}()
	res, err := s.write.ExecContext(ctx, `UPDATE mail_messages SET read_at = '' WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("message %q: %w", id, ports.ErrMailNotFound)
	}
	return nil
}

// DeleteMessage implements ports.MailStore. A reply to the deleted message
// stays in its thread with no link back; deleting a reply leaves its original
// with no reply.
func (s *Store) DeleteMessage(ctx context.Context, id string) (err error) {
	defer func() {
		if err == nil {
			s.mailChanged()
		}
	}()
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM mail_messages WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("message %q: %w", id, ports.ErrMailNotFound)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mail_messages SET reply_to = '' WHERE reply_to = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_attachments WHERE message_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteMailbox implements ports.MailStore.
func (s *Store) DeleteMailbox(ctx context.Context, name string, force bool) (_ ports.DeletedMailbox, err error) {
	defer func() {
		if err == nil {
			s.mailChanged()
		}
	}()
	var out ports.DeletedMailbox
	if domain.IsAgentsMailbox(name) {
		return out, fmt.Errorf("mailbox %q is reserved and cannot be deleted: %w", name, ports.ErrMailInvalid)
	}
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var typ string
	err = tx.QueryRowContext(ctx, `SELECT type FROM mailboxes WHERE name = ?`, name).Scan(&typ)
	if errors.Is(err, sql.ErrNoRows) {
		return out, fmt.Errorf("mailbox %q: %w", name, ports.ErrMailNotFound)
	}
	if err != nil {
		return out, err
	}
	const inBox = `address IN (SELECT address FROM mailbox_addresses WHERE mailbox = ?)`
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM mail_messages WHERE `+inBox, name).Scan(&out.Messages); err != nil {
		return out, err
	}
	if out.Messages > 0 && !force {
		return ports.DeletedMailbox{}, &ports.MailboxNotEmptyError{Name: name, Messages: out.Messages}
	}
	if out.Messages > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT name, size, ref FROM mail_attachments
			WHERE message_id IN (SELECT id FROM mail_messages WHERE `+inBox+`) ORDER BY message_id, pos`, name)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var a domain.MailAttachment
			if err := rows.Scan(&a.Name, &a.Size, &a.Ref); err != nil {
				rows.Close()
				return out, err
			}
			out.Attachments = append(out.Attachments, a)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return out, err
		}
		rows.Close()
		if _, err := tx.ExecContext(ctx, `DELETE FROM mail_attachments
			WHERE message_id IN (SELECT id FROM mail_messages WHERE `+inBox+`)`, name); err != nil {
			return out, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM mail_messages WHERE `+inBox, name); err != nil {
			return out, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mailbox_addresses WHERE mailbox = ?`, name); err != nil {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mailboxes WHERE name = ?`, name); err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return ports.DeletedMailbox{}, err
	}
	return out, nil
}

// ListUnansweredRequests implements ports.MailStore.
func (s *Store) ListUnansweredRequests(ctx context.Context) ([]domain.MailReplyRequest, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT a.mailbox, m.id, m.subject, m.sent_at
		FROM mail_messages m
		JOIN mailbox_addresses a ON a.address = m.address
		WHERE m.expects_reply = 1
		  AND NOT EXISTS (SELECT 1 FROM mail_messages r WHERE r.reply_to = m.id)
		  AND NOT (m.questions != '' AND m.answered_at != '')
		  AND NOT EXISTS (SELECT 1 FROM mail_messages c WHERE c.copy_of = m.id AND c.expects_reply = 1)
		ORDER BY a.mailbox, m.seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MailReplyRequest
	for rows.Next() {
		var r domain.MailReplyRequest
		var sent string
		if err := rows.Scan(&r.Mailbox, &r.ID, &r.Subject, &sent); err != nil {
			return nil, err
		}
		if r.SentAt, err = time.Parse(mailTimeFmt, sent); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UnreadCounts implements ports.MailStore.
func (s *Store) UnreadCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT a.mailbox, COUNT(*)
		FROM mail_messages m
		JOIN mailbox_addresses a ON a.address = m.address
		WHERE m.read_at = ''
		GROUP BY a.mailbox`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, rows.Err()
}

// MailboxSummaries returns, for every mailbox that has mail, its unread count
// (an unanswered question batch counts as unread even after it was read) and the subject of its newest message (latest sent_at; a tie goes to the
// later one), in one query that reads no body or attachment. sent_at is
// RFC3339Nano text with trailing zeros trimmed, so it is not ordered as text:
// seconds first, then the fraction padded to 9 digits.
func (s *Store) MailboxSummaries(ctx context.Context) ([]ports.MailboxSummary, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT mailbox, unread, subject FROM (
			SELECT a.mailbox AS mailbox,
				SUM(m.read_at = '' OR (m.questions != '' AND m.answered_at = '')) OVER (PARTITION BY a.mailbox) AS unread,
				m.subject AS subject,
				ROW_NUMBER() OVER (PARTITION BY a.mailbox ORDER BY substr(m.sent_at, 1, 19) DESC,
					substr(replace(substr(m.sent_at, 21), 'Z', '') || '000000000', 1, 9) DESC,
					m.seq DESC) AS rn
			FROM mail_messages m
			JOIN mailbox_addresses a ON a.address = m.address)
		WHERE rn = 1 ORDER BY mailbox`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.MailboxSummary
	for rows.Next() {
		var m ports.MailboxSummary
		if err := rows.Scan(&m.Mailbox, &m.Unread, &m.NewestSubject); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// TaskAddress implements ports.MailStore: the task's address, minted on first
// use from the store's entropy source (crypto/rand) and the same ever after.
func (s *Store) TaskAddress(ctx context.Context, projectDir, taskID string) (domain.TaskAddress, error) {
	if projectDir == "" || taskID == "" {
		return "", fmt.Errorf("a task address needs a project directory and a task id: %w", ports.ErrMailInvalid)
	}
	var got string
	err := s.read.QueryRowContext(ctx, `SELECT address FROM mail_task_addresses WHERE project_dir = ? AND task_id = ?`, projectDir, taskID).Scan(&got)
	if err == nil {
		return domain.TaskAddress(got), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// Another caller may have minted it since the read above.
	err = tx.QueryRowContext(ctx, `SELECT address FROM mail_task_addresses WHERE project_dir = ? AND task_id = ?`, projectDir, taskID).Scan(&got)
	if err == nil {
		return domain.TaskAddress(got), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var r io.Reader = rand.Reader
	if s.mailRand != nil {
		r = s.mailRand
	}
	addr, err := domain.NewTaskAddress(r)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO mail_task_addresses (address, project_dir, task_id) VALUES (?,?,?)`, string(addr), projectDir, taskID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO mailbox_addresses (address, mailbox) VALUES (?,?)`, string(addr), domain.AgentsMailbox); err != nil {
		return "", err
	}
	return addr, tx.Commit()
}

// ListTaskAddresses implements ports.MailStore. The latest attempt is not
// known here; the caller fills it in from the runs.
func (s *Store) ListTaskAddresses(ctx context.Context) ([]domain.MailTask, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT address, project_dir, task_id FROM mail_task_addresses ORDER BY project_dir, task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MailTask
	for rows.Next() {
		var t domain.MailTask
		var a string
		if err := rows.Scan(&a, &t.ProjectDir, &t.TaskID); err != nil {
			return nil, err
		}
		t.Address = domain.TaskAddress(a)
		out = append(out, t)
	}
	return out, rows.Err()
}

// answerAuthor names the human who answered: the author of the first answer
// that has one.
func answerAuthor(as []domain.Answer) string {
	for _, a := range as {
		if a.Author != "" {
			return a.Author
		}
	}
	return "human"
}
