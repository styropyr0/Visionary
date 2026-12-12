package agentapi

// The agent polls DatabasesPath with a server ingest key and watches the
// databases added in Visionary's Databases page, besides the ones named in
// VISIONARY_AGENT_DATABASES. The connection strings, passwords included, go
// only to the agent of the host they were assigned to.
const DatabasesPath = "/api/agent/v1/databases"

type DatabasesPoll struct {
	Host    string `json:"host"`
	Version string `json:"version"`
}

// DatabaseConn is one database to watch.
type DatabaseConn struct {
	// Name is how it is labelled: the Server of its reports.
	Name string `json:"name"`
	// URL is a postgres:// or mysql:// URL of a read-only monitoring user.
	URL string `json:"url"`
	// ErrorLog is the path of the server's error log on the agent's machine;
	// empty finds it where the server tells (MySQL's log_error).
	ErrorLog string `json:"error_log,omitempty"`
}

type Databases struct {
	// Version changes whenever the list does.
	Version   string         `json:"version"`
	Databases []DatabaseConn `json:"databases"`
	PollS     int            `json:"poll_s"`
}

// MaxDatabaseErrors are the most errors one server sends per report.
const MaxDatabaseErrors = 200

// DBError is one error the database server wrote to its own log.
type DBError struct {
	At string `json:"at"`
	// Level is ERROR, FATAL or PANIC.
	Level string `json:"level"`
	// Code is the SQLSTATE or the MySQL error code, when the line has one.
	Code     string `json:"code,omitempty"`
	Database string `json:"database,omitempty"`
	User     string `json:"user,omitempty"`
	Message  string `json:"message"`
	// Statement is the statement that failed, redacted.
	Statement string `json:"statement,omitempty"`
}
