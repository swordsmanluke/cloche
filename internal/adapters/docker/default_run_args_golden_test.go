package docker

// goldenDefaultCreate is the `docker create` line of a default run (no
// network_allow, no recording), captured from the code before the network
// sidecars were added. Changing it means a default run changed.
const goldenDefaultCreate = `create --workdir /workspace --log-driver json-file --init --add-host=host.docker.internal:host-gateway --dns 8.8.8.8 --dns 8.8.4.4 --name run-default -e CLOCHE_RUN_ID=run-default -e CLOCHE_ADDR=host.docker.internal:50051 -v <proj>/.cloche/runs/run-default:/workspace/.cloche/runs/run-default --user root proj:latest sh -c n=0; while [ ! -e /tmp/.cloche-workspace-ready ] && [ "$n" -lt 3000 ]; do sleep 0.1; n=$((n+1)); done; [ -e /tmp/.cloche-workspace-ready ] || { echo 'cloche: workspace was never seeded; refusing to start the agent' >&2; exit 99; }; chown -R agent:agent /home/agent/.claude 2>/dev/null && f=/home/agent/.claude/settings.json && [ -f "$f" ] && sed -i '/"enabledPlugins"/,/}/d' "$f"; exec gosu agent cloche-agent .cloche/.cloche`
