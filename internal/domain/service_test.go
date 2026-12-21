package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestValidateServices(t *testing.T) {
	db := domain.Service{Name: "db", Image: "postgres:16"}
	cases := []struct {
		name  string
		wf    domain.Workflow
		wants []string // one substring set per expected error, in order
	}{
		{"none", domain.Workflow{Name: "w"}, nil},
		{"valid", domain.Workflow{Name: "w", Services: []domain.Service{db, {Name: "cache", Image: "redis"}}}, nil},
		{"missing image", domain.Workflow{Name: "w", Services: []domain.Service{{Name: "db"}}}, []string{`service "db": image is required`}},
		{"duplicate", domain.Workflow{Name: "w", Services: []domain.Service{db, db}}, []string{`service "db" is declared more than once`}},
		{"locked", domain.Workflow{Name: "watcher", Config: map[string]string{"container.locked": "true"}, Services: []domain.Service{db}},
			[]string{`workflow "watcher": a container { locked = true } workflow may not declare services`}},
		{"network_allow", domain.Workflow{Name: "w", Config: map[string]string{"container.network_allow": "github.com"}, Services: []domain.Service{db}},
			[]string{`workflow "w": a workflow with container { network_allow`}},
		{"network_allow wildcard", domain.Workflow{Name: "w", Config: map[string]string{"container.network_allow": "*"}, Services: []domain.Service{db}}, nil},
		{"host", domain.Workflow{Name: "main", Location: domain.LocationHost, Services: []domain.Service{db}},
			[]string{`workflow "main": services are only supported in container workflows`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := tc.wf.ValidateServices()
			if assert.Len(t, errs, len(tc.wants), "%v", errs) {
				for i, w := range tc.wants {
					assert.Contains(t, errs[i], w)
				}
			}
		})
	}
}
