package dsl_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

func svcWorkflow(body string) string {
	return "workflow develop {\n" + body + "\n  step seed { run = \"true\" results = [success] }\n  seed:success -> done\n}"
}

func TestParseService_AllKeys(t *testing.T) {
	wf, err := dsl.Parse(svcWorkflow(`
  service db {
    image = "postgres:16"
    env.POSTGRES_PASSWORD = "dev"
    env.POSTGRES_DB = "app"
    ready = "pg_isready -U postgres"
    ready_timeout = "90s"
  }
  service cache { image = "redis:7" }`))
	require.NoError(t, err)
	require.Len(t, wf.Services, 2)
	assert.Equal(t, domain.Service{
		Name:         "db",
		Image:        "postgres:16",
		Env:          map[string]string{"POSTGRES_PASSWORD": "dev", "POSTGRES_DB": "app"},
		Ready:        "pg_isready -U postgres",
		ReadyTimeout: 90 * time.Second,
	}, wf.Services[0])
	assert.Equal(t, "cache", wf.Services[1].Name)
	assert.Equal(t, domain.DefaultServiceReadyTimeout, wf.Services[1].ReadyTimeout, "ready_timeout defaults to 60s")
	assert.Equal(t, 60*time.Second, domain.DefaultServiceReadyTimeout)
	assert.NotContains(t, wf.Config, "service.image", "a service block is not a config block")
}

func TestParseService_KeptAlongsideContainerBlock(t *testing.T) {
	wf, err := dsl.Parse(svcWorkflow(`
  container { image = "web" }
  service db { image = "web" }`))
	require.NoError(t, err)
	assert.Equal(t, "web", wf.Config["container.image"])
	require.Len(t, wf.Services, 1)
	assert.Equal(t, "web", wf.Services[0].Image)
}

func TestParseService_Errors(t *testing.T) {
	cases := []struct {
		name, body string
		wants      []string
	}{
		{"bad duration", `service db { image = "p" ready_timeout = "soonish" }`, []string{`service "db"`, "ready_timeout", `"soonish"`}},
		{"zero duration", `service db { image = "p" ready_timeout = "0s" }`, []string{`service "db"`, "ready_timeout"}},
		{"unknown key", `service db { image = "p" ports = "5432" }`, []string{`service "db"`, `unknown key "ports"`}},
		{"files key", `service db { files = "db/fixtures.sql" }`, []string{`service "db"`, `unknown key "files"`}},
		{"key set twice", `service db { image = "p" image = "q" }`, []string{`service "db"`, "image more than once"}},
		{"env set twice", `service db { env.A = "1" env.A = "2" }`, []string{`service "db"`, "env.A more than once"}},
		{"unquoted value", `service db { image = postgres }`, []string{`service "db"`, "quoted string"}},
		{"missing name", `service { image = "p" }`, []string{"expected service name"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := dsl.Parse(svcWorkflow(tc.body))
			require.Error(t, err)
			for _, w := range tc.wants {
				assert.Contains(t, err.Error(), w)
			}
		})
	}
}
