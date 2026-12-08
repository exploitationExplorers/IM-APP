package config

import "testing"

func TestAPIProcessMode(t *testing.T) {
	t.Setenv("APP_ENV", "oss-test")
	t.Setenv("API_PROCESS_MODE", "")
	t.Setenv("MIGRATIONS_MODE", "verify")
	t.Setenv("SEED_DEMO", "false")
	if workers, err := Load().StartAPIWorkers(); err != nil || !workers {
		t.Fatalf("existing instances must start workers: enabled=%v err=%v", workers, err)
	}

	t.Setenv("API_PROCESS_MODE", " HTTP-ONLY ")
	if workers, err := Load().StartAPIWorkers(); err != nil || workers {
		t.Fatalf("candidate must serve without workers: enabled=%v err=%v", workers, err)
	}

	t.Setenv("MIGRATIONS_MODE", "auto")
	if workers, err := Load().StartAPIWorkers(); err == nil || workers {
		t.Fatalf("candidate must reject automatic migrations: enabled=%v err=%v", workers, err)
	}
	t.Setenv("MIGRATIONS_MODE", "verify")
	t.Setenv("SEED_DEMO", "true")
	if workers, err := Load().StartAPIWorkers(); err == nil || workers {
		t.Fatalf("candidate must reject demo seed: enabled=%v err=%v", workers, err)
	}

	t.Setenv("API_PROCESS_MODE", "http-onyl")
	if workers, err := Load().StartAPIWorkers(); err == nil || workers {
		t.Fatalf("invalid mode must not start workers: enabled=%v err=%v", workers, err)
	}
}
