package features_test

import (
	"context"
	"os/exec"
	"sync"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// dockerAgentRuntime is the real docker adapter (Start, Wait, Logs, Stop,
// TeardownSidecar, RemoveEgressNetwork all hit Docker) with two test seams:
//
//   - the agent command is replaced by a shell script that exits with the
//     scenario's code, so the locked container, its egress sidecar and its
//     network are real but the agent is not;
//   - with agent set, the test sends AgentReady on the container's behalf
//     (its short ID, as cloche-agent reports its hostname): the scenario runs
//     no gRPC listener for a real agent to reach, and the step is then
//     pending when the script exits.
type dockerAgentRuntime struct {
	*docker.Runtime
	script string
	agent  bool

	pool *docker.ContainerPool
	mu   sync.Mutex
	ids  []string
}

func (d *dockerAgentRuntime) setPool(p *docker.ContainerPool) {
	d.pool = p
	// docker create, the egress sidecar and the lock-down take longer than
	// the fake's ready timeout.
	p.SetAgentReadyTimeout(30 * time.Second)
}

func (d *dockerAgentRuntime) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	// The locked wrapper joins the command with spaces into its own sh -c.
	cfg.Cmd = []string{"sh", "-c", "'" + d.script + "'"}
	id, err := d.Runtime.Start(ctx, cfg)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	d.ids = append(d.ids, id)
	d.mu.Unlock()
	if d.agent && len(id) >= 12 {
		go d.pool.NotifyReadyWithStream(id[:12], func(*pb.DaemonMessage) error { return nil })
	}
	return id, nil
}

func (d *dockerAgentRuntime) startedIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.ids...)
}

// removeAll removes the kept agent containers (and any egress left over).
func (d *dockerAgentRuntime) removeAll() {
	for _, id := range d.startedIDs() {
		if err := d.Runtime.Remove(context.Background(), id); err != nil {
			_ = exec.Command("docker", "rm", "-f", id).Run()
		}
	}
}
