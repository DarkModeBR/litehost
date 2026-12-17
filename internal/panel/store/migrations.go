package store

// migrations are applied in order, each in its own transaction.
var migrations = []string{
	`CREATE TABLE nodes (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		token_hash TEXT NOT NULL UNIQUE,
		hostname TEXT NOT NULL DEFAULT '',
		agent_version TEXT NOT NULL DEFAULT '',
		is_local INTEGER NOT NULL DEFAULT 0,
		total_mb INTEGER NOT NULL DEFAULT 0,
		swap_mb INTEGER NOT NULL DEFAULT 0,
		cpus INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		last_seen INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE bots (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		node_id TEXT NOT NULL REFERENCES nodes(id),
		language TEXT NOT NULL,
		entry TEXT NOT NULL,
		memory_mb INTEGER NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		status TEXT NOT NULL DEFAULT 'stopped',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX bots_node ON bots(node_id);
	CREATE TABLE bot_env (
		bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
		key TEXT NOT NULL,
		value BLOB NOT NULL,
		PRIMARY KEY (bot_id, key)
	);
	CREATE TABLE sessions (
		token_hash TEXT PRIMARY KEY,
		expires_at INTEGER NOT NULL
	);
	CREATE TABLE settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);`,
	`ALTER TABLE nodes ADD COLUMN ip TEXT NOT NULL DEFAULT '';
	ALTER TABLE nodes ADD COLUMN description TEXT NOT NULL DEFAULT '';
	ALTER TABLE nodes ADD COLUMN icon TEXT NOT NULL DEFAULT 'bi-hdd-rack';
	ALTER TABLE nodes ADD COLUMN color TEXT NOT NULL DEFAULT '#a3a3a3';`,
	`CREATE TABLE bot_versions (
		id TEXT PRIMARY KEY,
		bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
		created_at INTEGER NOT NULL,
		size INTEGER NOT NULL,
		file_count INTEGER NOT NULL,
		current INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX bot_versions_bot ON bot_versions(bot_id);`,
	`ALTER TABLE nodes ADD COLUMN account TEXT NOT NULL DEFAULT '';
	CREATE TABLE backups (
		id TEXT PRIMARY KEY,
		bot_id TEXT NOT NULL,
		node_id TEXT NOT NULL,
		kind TEXT NOT NULL,
		status TEXT NOT NULL,
		size INTEGER NOT NULL DEFAULT 0,
		version_id TEXT NOT NULL DEFAULT '',
		same_account INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);
	CREATE INDEX backups_bot ON backups(bot_id);
	CREATE INDEX backups_node ON backups(node_id);`,
	`CREATE TABLE bot_tombstones (
		bot_id TEXT NOT NULL,
		node_id TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (bot_id, node_id)
	);
	CREATE TABLE bot_code_restores (
		bot_id TEXT PRIMARY KEY REFERENCES bots(id) ON DELETE CASCADE,
		backup_at INTEGER NOT NULL
	);`,
	`ALTER TABLE bots ADD COLUMN site_enabled INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE bots ADD COLUMN site_slug TEXT NOT NULL DEFAULT '';
	ALTER TABLE bots ADD COLUMN site_port INTEGER NOT NULL DEFAULT 0;
	CREATE UNIQUE INDEX bots_site_slug ON bots(site_slug) WHERE site_slug <> '';`,
	// removed_at: the machine was removed from the panel while some of its bots stayed (they
	// have backups on other machines and can be restored elsewhere). Hidden from ListNodes,
	// its token revoked; the row goes once no bot refers to it.
	`ALTER TABLE nodes ADD COLUMN removed_at INTEGER NOT NULL DEFAULT 0;`,
}
