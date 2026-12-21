package config

import "testing"

func TestRecordDomains_OffByDefaultOnWhenSet(t *testing.T) {
	for _, c := range []struct {
		name, project, user string
		want                bool
	}{
		{"absent", "", "", false},
		{"false", "[network]\nrecord_domains = false\n", "", false},
		{"true", "[network]\nrecord_domains = true\n", "", true},
		{"user file turns it on when the project is silent", "[git]\nname = \"x\"\n", "[network]\nrecord_domains = true\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Load(setup(t, c.project, c.user))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Network.RecordDomains != c.want {
				t.Fatalf("RecordDomains = %v, want %v", cfg.Network.RecordDomains, c.want)
			}
		})
	}
}
