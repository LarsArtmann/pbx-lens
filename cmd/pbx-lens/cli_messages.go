package main

import errorfamily "github.com/larsartmann/go-error-family"

// The CLI boundary renders a classified error from its CODE: the error
// library looks a What/Why/Fix template up by code and, finding none,
// prints the bare code over the family's default advice ("Check your input
// and try again") — advice that is simply wrong for a wrong file. The
// templates below are the operator-facing text for the codes the
// identity-export verb can raise, plus the output-path code it shares with
// backup, the backup's own codes, the purge and retention codes, and the
// simulate codes. Every other lens.* code still takes that fallback; the
// repository's task list tracks which ones are still to be registered.

// errMissingAuthDB rejects an identity-reading verb invoked without -auth-db.
func errMissingAuthDB(verb string) error {
	return errorfamily.NewRejection("lens.cli.missing_auth_db", verb+" needs -auth-db <identity.db>").
		WithContext("command", verb)
}

// errMissingOut rejects a file-writing verb invoked without -out.
func errMissingOut(verb string) error {
	return errorfamily.NewRejection("lens.cli.missing_out", verb+" needs -out <path>").
		WithContext("command", verb)
}

// backupHelpLine is the one escape line every backup code shares.
const backupHelpLine = "pbx-lens backup -h lists every flag."

// simulateHelpLine is the one escape line every simulate code shares.
const simulateHelpLine = "pbx-lens simulate -h lists every flag."

// registerCLITemplates installs the CLI's What/Why/Fix templates (see the
// file comment). main calls it once, before any verb can fail.
func registerCLITemplates() {
	for code, template := range cliTemplates() {
		errorfamily.RegisterTemplate(code, template)
	}
}

// cliTemplates lists the registered templates by error code. Placeholders
// ({dsn}, {cause}, {out}, {command}, {context}, {contexts}) are filled from
// the error's context; TestIdentityExportErrorsTellTheOperatorWhatToDo
// renders every code and fails on an unfilled one, so a context-key typo
// cannot ship.
func cliTemplates() map[string]errorfamily.MessageTemplate {
	return map[string]errorfamily.MessageTemplate{
		"lens.cli.missing_auth_db": {
			What:   "The identity database is missing from the command line.",
			Why:    "{command} reads the identity database — the serve verb's -auth-db file — and will not guess which file that is.",
			Fix:    "Add -auth-db <identity.db>: the file serve was started with, never the call index's -db.",
			WayOut: "pbx-lens identity-export -h lists every flag.",
		},
		"lens.cli.missing_out": {
			What: "The output path is missing from the command line.",
			Why:  "{command} writes a file and needs to know where.",
			Fix:  "Add -out <path> naming the file {command} should write.",
		},
		"lens.web.identity_db_missing": {
			What: "No identity database exists at {dsn}.",
			Why:  "identity-export only reads an existing identity database — it never creates one, so a wrong path cannot pass as an empty export.",
			Fix:  "Pass the serve verb's -auth-db file (identity.db); the -auth-db path serve was started with is in its systemd unit.",
		},
		"lens.web.identity_not_identity_db": {
			What: "{dsn} is not an identity database.",
			Why:  "The file carries none of the identity tables — most likely it is the call index. Nothing was written to it.",
			Fix:  "Pass the serve verb's -auth-db file (identity.db), not the call index's -db (calls.db).",
		},
		"lens.web.identity_db_unreadable": {
			What: "{dsn} cannot be read as a SQLite database: {cause}",
			Why:  "identity-export only reads an existing identity database, and this file is not one it can open.",
			Fix:  "Check the path and the file's permissions; it must be the serve verb's -auth-db file.",
		},
		"lens.identity_export.out": {
			What: "The export could not be written to {out}: {cause}",
			Why:  "The identity database was read, but staging or publishing the artifact failed.",
			Fix:  "Check that the directory exists and is writable, then run the command again — the identity database itself was not changed.",
		},
		"lens.backup.missing_dsn": {
			What:   "The database path is missing from the backup command.",
			Why:    "backup copies the call index named by -db and will not guess which file to copy.",
			Fix:    "Run pbx-lens backup -db <dsn> -out <snapshot.db>, where -db is the index database the serve verb runs on.",
			WayOut: backupHelpLine,
		},
		"lens.backup.missing_out": {
			What:   "The snapshot path is missing from the backup command.",
			Why:    "backup writes its copy of the index to the -out path and the post-copy verify reads the same file, so it will not guess where to put it.",
			Fix:    "Add -out <snapshot.db> naming the snapshot file, then run pbx-lens backup -db <dsn> -out <snapshot.db>.",
			WayOut: backupHelpLine,
		},
		"lens.backup.open": {
			What:   "The backup could not open the source database.",
			Why:    "The sqlite driver refused the -db value before any read started, and the source database was not changed.",
			Fix:    "Check the -db path and DSN, then run pbx-lens backup -db <dsn> -out <snapshot.db> again.",
			WayOut: backupHelpLine,
		},
		"lens.backup.vacuum": {
			What:   "The snapshot copy of the call index could not be written.",
			Why:    "The copy step (VACUUM INTO) failed partway; the source database was only read, so it is untouched, and the half-written staging file is removed.",
			Fix:    "Check free disk space beside -out and that the -db file is readable, then run pbx-lens backup -db <dsn> -out <snapshot.db> again.",
			WayOut: backupHelpLine,
		},
		"lens.backup.sync": {
			What:   "The staged snapshot could not be flushed to disk.",
			Why:    "The copy was written but the fsync failed (usually a full or failing disk), and neither the source database nor the previous snapshot was changed.",
			Fix:    "Check free space and health of the disk holding -out, then run pbx-lens backup -db <dsn> -out <snapshot.db> again.",
			WayOut: backupHelpLine,
		},
		"lens.backup.publish": {
			What:   "The finished snapshot could not be moved into place.",
			Why:    "The staging file was written but the rename onto the -out path failed, so the previous snapshot at -out is still the one on disk.",
			Fix:    "Check that the -out directory exists and is writable, then run pbx-lens backup -db <dsn> -out <snapshot.db> again.",
			WayOut: backupHelpLine,
		},
		"lens.backup.sync_dir": {
			What:   "The new snapshot is in place but its directory entry could not be flushed to disk.",
			Why:    "The snapshot file itself is complete, but the durability of its name was not confirmed, so a crash right after could leave the old snapshot visible.",
			Fix:    "Run pbx-lens backup -db <dsn> -out <snapshot.db> again to rewrite and re-flush the snapshot; if it recurs, check the disk's health.",
			WayOut: backupHelpLine,
		},
		"lens.backup.verify_open": {
			What:   "The published snapshot could not be opened for verification.",
			Why:    "The file at the -out path is unreadable or not a plain file; the live index database is not involved and was not changed.",
			Fix:    "Check the -out path and its permissions, then run pbx-lens backup -db <dsn> -out <snapshot.db> to write a fresh snapshot.",
			WayOut: backupHelpLine,
		},
		"lens.backup.verify_integrity": {
			What:   "The snapshot failed the sqlite integrity check.",
			Why:    "Reading the snapshot's pages failed, so the snapshot is damaged, not the live database.",
			Fix:    "Run pbx-lens backup -db <dsn> -out <snapshot.db> to replace it; if the fresh snapshot also fails, check the disk.",
			WayOut: backupHelpLine,
		},
		"lens.backup.verify_corrupt": {
			What:   "The snapshot is corrupt and must not be used for staging.",
			Why:    "integrity_check reported damage inside the snapshot file; the live database was not touched.",
			Fix:    "Run pbx-lens backup -db <dsn> -out <snapshot.db> to write a good snapshot, and keep the last known-good one for staging.",
			WayOut: backupHelpLine,
		},
		"lens.backup.verify_schema": {
			What:   "The snapshot's table list could not be read.",
			Why:    "The schema query failed, so the file is not verifiably a lens index snapshot; the live database is fine.",
			Fix:    "Run pbx-lens backup -db <dsn> -out <snapshot.db> again to write a fresh snapshot.",
			WayOut: backupHelpLine,
		},
		"lens.backup.verify_empty": {
			What:   "The snapshot contains no tables, so it is not a lens index snapshot.",
			Why:    "The file is a valid but empty sqlite database, as a truncated or overwritten snapshot would be; the live index was not changed.",
			Fix:    "Check that nothing else writes to the -out path, then run pbx-lens backup -db <dsn> -out <snapshot.db> again.",
			WayOut: backupHelpLine,
		},
		"lens.purge.missing_max_age": {
			What:   "The retention window is missing from the purge command.",
			Why:    "purge retires every indexed call older than the window, and retention must be explicit, never guessed.",
			Fix:    "Run pbx-lens purge -db <dsn> -max-age 2160h (2160h = 90 days); add -dry-run to list what would be retired first.",
			WayOut: "pbx-lens purge -h lists every flag.",
		},
		"lens.purge.bad_max_age": {
			What:   "The -max-age value is not a positive Go duration.",
			Why:    "The retention window must parse as a duration such as 720h (30 days) or 2160h (90 days).",
			Fix:    "Run pbx-lens purge -db <dsn> -max-age 2160h, or add -dry-run to preview the retirement first.",
			WayOut: "pbx-lens purge -h lists every flag.",
		},
		"lens.retention.overage_scan_failed": {
			What: "The scan for indexed calls older than the retention window failed.",
			Why:  "Reading the index failed temporarily; nothing was retired and no data was lost.",
			Fix:  "Retry the purge in a few moments (start with pbx-lens purge -db <dsn> -max-age <duration> -dry-run); nothing needs repairing first.",
		},
		"lens.cli.missing_dest": {
			What:   "The dialled number is missing from the command line.",
			Why:    "simulate dials one call and needs a destination; without -dest it cannot start.",
			Fix:    "Run pbx-lens simulate -dest <number> <dialplan-dir>.",
			WayOut: simulateHelpLine,
		},
		"lens.cli.bad_args": {
			What:   "The dialplan directory is missing from the command line, or several were named.",
			Why:    "simulate reads exactly one directory of generated FreeSWITCH dialplan XML and will not guess between several; flags go before that directory.",
			Fix:    "Run pbx-lens simulate -dest <number> [flags] <dialplan-dir> with exactly one directory, named last.",
			WayOut: simulateHelpLine,
		},
		"lens.dialplan.bad_context": {
			What:   "The -context value names a context the dialplan does not hold: {context}.",
			Why:    "simulate routes the call through one existing context, and the dialplan directory holds only: {contexts}.",
			Fix:    "Run pbx-lens simulate -dest <number> [-context <name>] <dialplan-dir> with one of those names, or leave -context out to enter on the context a real call would take.",
			WayOut: simulateHelpLine,
		},
		"lens.dialplan.bad_destination": {
			What:   "The destination is not a dialable number.",
			Why:    "simulate dials one number through the dialplan, and the destination must be 1 to 20 characters from the dialable alphabet: digits, +, * or #.",
			Fix:    "Run pbx-lens simulate -dest <number> <dialplan-dir> with 1 to 20 characters from that alphabet.",
			WayOut: simulateHelpLine,
		},
		"lens.dialplan.bad_time": {
			What:   "The -when value has the wrong shape.",
			Why:    "The evaluation instant must match YYYY-MM-DD HH:MM (T instead of the space is allowed) and must name a real date and time: an impossible date or an out-of-range hour or minute is refused.",
			Fix:    "Run pbx-lens simulate -dest <number> <dialplan-dir> -when 2026-01-31T14:30 (a space in place of T also works).",
			WayOut: simulateHelpLine,
		},
		"lens.dialplan.invalid": {
			What:   "The dialplan directory could not be loaded.",
			Why:    "Load failed because the directory is unreadable, holds no *.xml file, or a file cannot be read or parsed; a context without a name also stops the load. Nothing was dialled and nothing was changed.",
			Fix:    "Check the directory holds readable FreeSWITCH dialplan XML with named contexts, then run pbx-lens simulate -dest <number> <dialplan-dir> again.",
			WayOut: simulateHelpLine,
		},
		"lens.dialplan.unsupported": {
			What:   "The dialplan uses a construct the simulator refuses to interpret.",
			Why:    "The load or run met an application the simulator does not know, a voicemail action naming no profile, a malformed regular expression, an unmodelled time condition attribute, or a time range that is not a value or an inclusive A-B range.",
			Fix:    "Simplify the dialplan to constructs the simulator models, then run pbx-lens simulate -dest <number> <dialplan-dir> again.",
			WayOut: simulateHelpLine,
		},
		"lens.retention.oldest_scan_failed": {
			What: "The scan for the oldest indexed call failed.",
			Why:  "The one-row read behind the purge-lag figure failed temporarily; nothing was changed.",
			Fix:  "Retry in a few moments; if it keeps failing, check the index database and its disk.",
		},
	}
}
