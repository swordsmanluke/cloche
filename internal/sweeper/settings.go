// Package sweeper deletes Cloche's old stopped containers: failed ones after a
// number of days, and any stopped one past a shorter age while the disk is
// too full. Its settings live in the daemon's store and are read afresh by
// every sweep, so a change applies without a restart.
package sweeper

import (
	"context"
	"fmt"
	"log"
	"strconv"
)

// Settings are the three values the owner sets on the System page.
type Settings struct {
	KeepFailedDays       int // failed containers are kept this many days
	DiskThresholdPercent int // "full" is a disk fuller than this
	FullDiskAgeHours     int // on a full disk, stopped containers older than this go
}

// Defaults are the settings of a daemon whose owner never changed them.
var Defaults = Settings{KeepFailedDays: 7, DiskThresholdPercent: 90, FullDiskAgeHours: 4}

// Bounds of the values the System page saves; Load applies the same ones to stored values.
const (
	maxKeepDays  = 3650
	maxDiskPct   = 100
	maxFullHours = 87600
)

// Validate says what is wrong with s, or returns nil.
func (s Settings) Validate() error {
	if s.KeepFailedDays < 1 || s.KeepFailedDays > maxKeepDays {
		return fmt.Errorf("keep failed containers for must be a whole number of days from 1 to 3650")
	}
	if s.DiskThresholdPercent < 1 || s.DiskThresholdPercent > maxDiskPct {
		return fmt.Errorf("disk fullness threshold must be a whole number of percent from 1 to 100")
	}
	if s.FullDiskAgeHours < 1 || s.FullDiskAgeHours > maxFullHours {
		return fmt.Errorf("full-disk container age must be a whole number of hours from 1 to 87600")
	}
	return nil
}

// SettingsStore keeps named values. A missing key reports ok = false.
type SettingsStore interface {
	GetSetting(ctx context.Context, key string) (value string, ok bool, err error)
	SetSetting(ctx context.Context, key, value string) error
}

const (
	keyKeepDays  = "cleanup.keep_failed_days"
	keyDiskPct   = "cleanup.disk_threshold_percent"
	keyFullHours = "cleanup.full_disk_age_hours"
)

// Load reads the settings; one never saved has its default, and so does one that is
// not a whole number or is outside the range Validate allows (that fallback is logged).
func Load(ctx context.Context, st SettingsStore) (Settings, error) {
	s := Defaults
	for _, f := range []struct {
		key, label string
		dst        *int
		min, max   int
	}{
		{keyKeepDays, "keep days", &s.KeepFailedDays, 1, maxKeepDays},
		{keyDiskPct, "disk threshold", &s.DiskThresholdPercent, 1, maxDiskPct},
		{keyFullHours, "full-disk age", &s.FullDiskAgeHours, 1, maxFullHours},
	} {
		v, ok, err := st.GetSetting(ctx, f.key)
		if err != nil {
			return Defaults, fmt.Errorf("reading setting %s: %w", f.key, err)
		}
		if !ok {
			continue
		}
		n, convErr := strconv.Atoi(v)
		if convErr != nil || n < f.min || n > f.max {
			log.Printf("sweeper: the %s setting was out of range (stored %s = %q, allowed whole numbers %d to %d) and the default %d was used",
				f.label, f.key, v, f.min, f.max, *f.dst)
			continue
		}
		*f.dst = n
	}
	return s, nil
}

// Save stores valid settings.
func Save(ctx context.Context, st SettingsStore, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	for key, n := range map[string]int{keyKeepDays: s.KeepFailedDays, keyDiskPct: s.DiskThresholdPercent, keyFullHours: s.FullDiskAgeHours} {
		if err := st.SetSetting(ctx, key, strconv.Itoa(n)); err != nil {
			return fmt.Errorf("saving setting %s: %w", key, err)
		}
	}
	return nil
}
