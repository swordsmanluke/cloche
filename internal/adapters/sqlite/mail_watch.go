package sqlite

// SubscribeMail returns a channel that receives a value after mail state
// changes (a message sent, replied to, answered, read, marked unread or
// deleted; a mailbox created or deleted), and a function that ends the
// subscription. Changes are coalesced: a subscriber that has not yet taken
// the last value gets no second one, so a slow reader is never blocked on and
// never misses that something changed. The value says only "read again".
func (s *Store) SubscribeMail() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mailSubMu.Lock()
	if s.mailSubs == nil {
		s.mailSubs = map[chan struct{}]struct{}{}
	}
	s.mailSubs[ch] = struct{}{}
	s.mailSubMu.Unlock()
	return ch, func() {
		s.mailSubMu.Lock()
		delete(s.mailSubs, ch)
		s.mailSubMu.Unlock()
	}
}

// mailChanged tells every subscriber that mail state changed. It never blocks.
func (s *Store) mailChanged() {
	s.mailSubMu.Lock()
	defer s.mailSubMu.Unlock()
	for ch := range s.mailSubs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
