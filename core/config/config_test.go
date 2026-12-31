package config

import (
	"testing"

	"github.com/gtl-gh/go-fast-dev/core/config/source/memory"
)

func TestSetupSingleAndMultiDatasourcesAndExtend(t *testing.T) {
	type sampleExt struct {
		Enabled bool   `json:"enabled"`
		Name    string `json:"name"`
	}
	getExt := RegisterExtend[sampleExt]("test_core_cfg_ext")

	raw := []byte(`
settings:
  application:
    mode: prod
    port: 8088
  database:
    driver: sqlite
    source: ":memory:"
    replicas:
      - ":memory:"
    policy: round_robin
  datasources:
    analytics:
      driver: postgres
      source: postgres://u:p@127.0.0.1:5432/ana
  extend:
    test_core_cfg_ext:
      enabled: true
      name: fastdev
`)
	origApp := *ApplicationConfig
	origDB := *DatabaseConfig
	origDS := DatasourcesConfig
	t.Cleanup(func() {
		*ApplicationConfig = origApp
		*DatabaseConfig = origDB
		DatasourcesConfig = origDS
	})

	Setup(memory.NewSource(memory.WithYAML(raw)))

	if ApplicationConfig.Mode != "prod" || ApplicationConfig.Port != 8088 {
		t.Fatalf("unexpected ApplicationConfig: %+v", ApplicationConfig)
	}
	if DatabaseConfig.Driver != "sqlite" || len(DatabaseConfig.Replicas) != 1 || DatabaseConfig.Policy != "round_robin" {
		t.Fatalf("unexpected DatabaseConfig: %+v", DatabaseConfig)
	}
	if ds, ok := DatasourcesConfig["analytics"]; !ok || ds.Driver != "postgres" {
		t.Fatalf("unexpected DatasourcesConfig: %+v", DatasourcesConfig)
	}
	ext := getExt()
	if !ext.Enabled || ext.Name != "fastdev" {
		t.Fatalf("unexpected extend snapshot: %+v", ext)
	}
}
