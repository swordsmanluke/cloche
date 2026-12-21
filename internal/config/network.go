package config

// RecordsDomains reports whether the project has domain recording switched on
// ([network] record_domains in .cloche/config.toml, or in the user's own
// ~/.config/cloche/<project>/config.toml, which is merged over it). A file
// that cannot be read counts as off.
func RecordsDomains(projectDir string) bool {
	cfg, err := Load(projectDir)
	return err == nil && cfg.Network.RecordDomains
}
