package config

import "fmt"

// StartAPIWorkers reports whether the API instance should run background jobs.
// A candidate can serve requests while the existing instance owns the jobs.
func (c Config) StartAPIWorkers() (bool, error) {
	switch c.APIProcessMode {
	case "", "combined":
		return true, nil
	case "http-only":
		if c.MigrationsMode != "verify" || c.SeedDemo {
			return false, fmt.Errorf("http-only requires MIGRATIONS_MODE=verify and SEED_DEMO=false")
		}
		return false, nil
	default:
		return false, fmt.Errorf("API_PROCESS_MODE must be combined or http-only")
	}
}
