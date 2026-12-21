package disclosure

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNothingOnByDefault(t *testing.T) {
	for _, s := range []State{{}, {NetworkAllow: []string{"*"}}, {NetworkAllow: []string{" "}}, {CAPath: "/ca", CASource: "/c"}} {
		assert.False(t, PlanFor(s).Needed, "%+v", s)
		assert.Empty(t, Disclosures(s))
		assert.Empty(t, Notice(s))
		assert.Empty(t, Marker(s))
		assert.Empty(t, Hash(s))
	}
}

// Recording alone gives a plan at once: there is no acknowledgement to read.
func TestPlan_RecordingTakesEffectWithoutAcknowledgement(t *testing.T) {
	p := PlanFor(State{Recording: true})
	assert.True(t, p.Needed)
	assert.True(t, p.Recording)
	assert.False(t, p.Egress)
	assert.True(t, PlanFor(State{NetworkAllow: []string{"github.com"}}).Egress)
}

func TestCADisclosedAsCustomisationWithItsConfigFile(t *testing.T) {
	s := State{NetworkAllow: []string{"github.com"}, CAPath: "/etc/corp-ca", CASource: "/home/u/.config/cloche/config"}
	var ca *Item
	for _, it := range Disclosures(s) {
		if it.Kind == "ca" {
			it := it
			ca = &it
		}
	}
	if assert.NotNil(t, ca) {
		text := strings.Join(ca.Lines, " ")
		assert.Contains(t, text, "/etc/corp-ca")
		assert.Contains(t, text, "/home/u/.config/cloche/config")
		assert.Contains(t, text, "agent container")
		assert.Contains(t, text, "replace")
		assert.Contains(t, text, "public")
	}
	s.CAPath = ""
	for _, it := range Disclosures(s) {
		assert.NotEqual(t, "ca", it.Kind)
	}
	assert.Contains(t, Marker(State{NetworkAllow: []string{"a"}, CAPath: "/x"}), "custom CA")
}

func TestNoticeIsShortAndPointsAtSafety(t *testing.T) {
	n := Notice(State{NetworkAllow: []string{"github.com"}})
	assert.LessOrEqual(t, len(strings.Split(strings.TrimSpace(n), "\n")), 3)
	assert.Contains(t, n, "SAFETY.md#network-sidecars")
	assert.Contains(t, n, "records only")
}

type memStore map[string]string

func (m memStore) Last(p string) string { return m[p] }
func (m memStore) Set(p, h string)      { m[p] = h }

func TestNoticeShownOnceThenAgainAfterAChange(t *testing.T) {
	store := memStore{}
	a := State{NetworkAllow: []string{"github.com"}}
	_, shown := NoticeOnce(store, "p", a)
	assert.True(t, shown)
	_, shown = NoticeOnce(store, "p", a)
	assert.False(t, shown, "not on a repeat")
	_, shown = NoticeOnce(store, "p", State{NetworkAllow: []string{"github.com", "x.org"}})
	assert.True(t, shown, "again after a change")
	_, shown = NoticeOnce(store, "p", State{})
	assert.False(t, shown, "nothing set up, nothing to say")
	assert.True(t, NeedsNotice("", "abc"))
	assert.False(t, NeedsNotice("abc", "abc"))
	assert.False(t, NeedsNotice("abc", ""))
}

func TestFileStoreRoundTrip(t *testing.T) {
	fs := &FileStore{Path: t.TempDir() + "/n/notice.json"}
	assert.Equal(t, "", fs.Last("p"))
	fs.Set("p", "h1")
	assert.Equal(t, "h1", (&FileStore{Path: fs.Path}).Last("p"))
}

func TestCADisclosureSaysNodeExtraCAIsBundleFileOnly(t *testing.T) {
	s := State{NetworkAllow: []string{"github.com"}, CAPath: "/etc/corp-ca", CASource: "cfg"}
	var text string
	for _, it := range Disclosures(s) {
		if it.Kind == "ca" {
			text = strings.Join(it.Lines, " ")
		}
	}
	assert.Contains(t, text, "NODE_EXTRA_CA_CERTS is set only when ca_path is a bundle file")
	assert.Contains(t, text, "Node gets no extra CA when ca_path is a directory")
	assert.Contains(t, text, "CA-only bundle file still works for Node but other clients fail verification")
	assert.NotContains(t, text, "only adds to it")
}
