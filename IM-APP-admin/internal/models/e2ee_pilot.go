package models

type E2EEPilotAccount struct {
	UserID      string `json:"userId"`
	Fingerprint string `json:"fingerprint"`
}

type E2EEPilot struct {
	Enabled  bool               `json:"enabled"`
	Accounts []E2EEPilotAccount `json:"accounts"`
}
