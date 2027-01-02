package backup

import "github.com/zkingboos/verto/internal/instance"

// Tables lists every control-plane table stored in an archive, parents before
// children: a restore loads them in this order and clears them in reverse.
//
// This allowlist is the only source of table names used to build SQL in this
// package. TestEveryTableIsClassified fails when a migration adds a table that
// is in neither this list nor excludedTables, so new state cannot be silently
// left out of backups.
var Tables = []string{
	"users",
	"agents",
	"central_settings",
	"managed_domains",
	"service_providers",
	"workspaces",
	"apps",
	"user_invitations",
	"permission_grants",
	"environments",
	"deploy_tokens",
	"oidc_trust_policies",
	"managed_resources",
	"access_policies",
	"environment_integrations",
	"environment_variables",
	"environment_domains",
	"sealed_secret_repos",
	"sealed_secret_changes",
	"deploys",
	"deploy_events",
}

// volatileColumns change without anyone changing the configuration. They are
// archived, but ignored when deciding whether a snapshot is worth uploading.
var volatileColumns = map[string][]string{
	"agents": {"last_seen"},                   // every agent poll
	"users":  {"updated_at", "last_login_at"}, // every sign-in
}

// rowFilters are SQL conditions naming the rows that belong in an archive. The
// others are neither archived nor restored, not even from an edited file. The
// setup token claims an instance: it must only ever come from that instance's
// own log.
var rowFilters = map[string]string{
	"central_settings": "key <> '" + instance.KeySetupToken + "'",
}

// transientTables are never archived but are cleared by a restore: they only
// make sense next to the state being replaced (a stale agent command must not
// run against restored environments).
var transientTables = []string{"agent_commands"}

// excludedTables are neither archived nor touched by a restore.
var excludedTables = []string{
	"backup_config", // this instance's target, schedule and passphrase
	"backup_runs",   // this instance's history
	"audit_logs",    // append-only: a restore must not erase or rewrite the trail
	// Redeemed single-use tickets: clearing or replacing them would let a
	// ticket be used twice.
	"access_tickets_used",
	"goose_db_version",
}
