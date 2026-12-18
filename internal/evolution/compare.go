package evolution

type Outcome struct {
	Passed         int   `json:"passed"`
	Total          int   `json:"total"`
	ElapsedMicros  int64 `json:"elapsed_micros"`
	FileCalls      int   `json:"file_calls"`
	BilledMicroUSD int64 `json:"billed_microusd"`
	ManualRepairs  int   `json:"manual_repairs"`
}

type Comparison struct {
	Suite       string  `json:"suite"`
	SuiteDigest string  `json:"suite_sha256"`
	Baseline    Outcome `json:"baseline"`
	Candidate   Outcome `json:"candidate"`
	Result      string  `json:"result"`
}
