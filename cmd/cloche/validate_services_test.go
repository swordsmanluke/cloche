package main

import "testing"

const svcValidateSteps = `
  step seed {
    run = "psql -h db -U postgres -f db/fixtures.sql"
    results = [success]
  }
  seed:success -> done
}
`

func TestValidateProject_ServiceBlockValid(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "seeded.cloche", `workflow seeded {
  service db {
    image = "postgres:16"
    env.POSTGRES_PASSWORD = "dev"
    ready = "pg_isready -U postgres"
  }`+svcValidateSteps)
	if errs := validateProject(dir, ""); len(errs) > 0 {
		t.Errorf("expected no errors, got: %v", errs)
	}
}

func TestValidateProject_ServiceInNetworkAllowWorkflow(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "watcher.cloche", `workflow watcher {
  container { network_allow = ["github.com"] }
  service db { image = "postgres:16" }`+svcValidateSteps)
	onlyError(t, validateProject(dir, ""), "watcher.cloche:", `workflow "watcher"`, `network_allow`, "may not declare services")
}

func TestValidateProject_ServiceMissingImage(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "seeded.cloche", `workflow seeded {
  service db { ready = "pg_isready" }`+svcValidateSteps)
	onlyError(t, validateProject(dir, ""), "seeded.cloche:", `service "db": image is required`)
}

func TestValidateProject_ServiceBadReadyTimeout(t *testing.T) {
	dir := setupValidProject(t)
	writeCloche(t, dir, "seeded.cloche", `workflow seeded {
  service db { image = "postgres:16" ready_timeout = "soonish" }`+svcValidateSteps)
	onlyError(t, validateProject(dir, ""), "seeded.cloche:", `service "db"`, "ready_timeout")
}
