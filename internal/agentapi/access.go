package agentapi

// Access is the country rules of one host, carried by the blocks poll. A nil
// Access means no change
type Access struct {
	Version string `json:"version"`
	// Same says the agent already has this version, so the rest is left out
	Same bool `json:"same,omitempty"`
	// TrialS is how long until the agent lifts the rules by itself, unless the
	// server says otherwise before then. 0 means they are confirmed
	TrialS int `json:"trial_s,omitempty"`
	// Allow are the addresses and ranges no rule may refuse
	Allow []string     `json:"allow,omitempty"`
	Rules []AccessRule `json:"rules,omitempty"`
}

// AccessRule refuses new connections from its ranges, or with Only from
// everywhere else
type AccessRule struct {
	ID int64 `json:"id"`
	// Container limits the rule to the ports this container publishes
	Container string   `json:"container,omitempty"`
	Only      bool     `json:"only,omitempty"`
	Ranges    []string `json:"ranges"`
}

// AccessState is what an agent last did with its country rules
type AccessState struct {
	Version string `json:"version"`
	// Have is the version the agent last received, applied or not
	Have   string `json:"have,omitempty"`
	Ranges int    `json:"ranges"`
	Error  string `json:"error,omitempty"`
	// Notes say why a rule does nothing, by rule ID
	Notes map[int64]string `json:"notes,omitempty"`
}
