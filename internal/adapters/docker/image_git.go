package docker

import "strings"

// ImageGitProbeScript is run by `cloche doctor` in a throwaway container of the
// project image, and of the DRA image in a project with a DRA. It exercises what the filtered seed (seedFiltered) needs of
// the container's git: cone-mode sparse checkout, a --filter=sparse:oid pack,
// and indexing that pack as a promisor pack. Each capability that works prints
// its name on a line of its own; the script stops at the first that fails.
const ImageGitProbeScript = `set -e
d=$(mktemp -d) && cd "$d" && git init -q . && mkdir sub && echo x > sub/f && echo y > top
git add -A && git -c user.name=doctor -c user.email=doctor@localhost commit -qm probe
git sparse-checkout set --cone sub && echo cone
b=$(printf '/*\n!/*/\n/sub/\n' | git hash-object -w --stdin)
git rev-parse HEAD | git pack-objects --revs --stdout --quiet --filter=sparse:oid=$b > p.pack && echo sparse-oid
git init -q recv && git -C recv index-pack --stdin --promisor < p.pack >/dev/null && echo promisor
rm -rf "$d"`

// ImageGitMissing returns what the image's git lacks, given the probe's output
// and the error of running it: nil when it can receive a filtered seed.
func ImageGitMissing(out string, runErr error) []string {
	have := map[string]bool{}
	for _, l := range strings.Fields(out) {
		have[l] = true
	}
	var missing []string
	for _, c := range []struct{ key, name string }{
		{"cone", "cone-mode sparse checkout"}, {"sparse-oid", "sparse:oid pack filters"}, {"promisor", "promisor packs"},
	} {
		if !have[c.key] {
			missing = append(missing, c.name)
		}
	}
	if len(missing) == 0 && runErr != nil {
		missing = append(missing, "the probe (it exited with "+runErr.Error()+")")
	}
	return missing
}
