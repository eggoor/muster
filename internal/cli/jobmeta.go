package cli

type jobMeta struct {
	ID             string   `json:"id"`
	CreatedAt      string   `json:"created_at"`
	Kind           string   `json:"kind"`
	Repo           string   `json:"repo,omitempty"`
	ProvidersTried []string `json:"providers_tried,omitempty"`
	Status         string   `json:"status"`
	Provider       string   `json:"provider,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	ExitCode       int      `json:"exit_code"`
	Duration       string   `json:"duration,omitempty"`
	DurationMS     int64    `json:"duration_ms,omitempty"`
	BriefPath      string   `json:"brief_path,omitempty"`
}
