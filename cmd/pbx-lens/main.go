package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	errorfamily "github.com/larsartmann/go-error-family"
)

const (
	version = "0.4.0"

	minArgs   = 2
	exitUsage = 2
)

func main() {
	registerCLITemplates()

	subcommands := map[string]func([]string){
		"smoke":           smoke,
		"ingest-cdr":      ingestCDR,
		"ingest-telnyx":   ingestTelnyx,
		"refresh":         refresh,
		"ingest-webhook":  ingestWebhook,
		"ingest-agent":    ingestAgent,
		"serve":           serveCmd,
		"backup":          backupCmd,
		"identity-export": identityExportCmd,
		"purge":           purgeCmd,
		"catalog":         catalogCmd,
		"simulate":        simulate,
	}

	if len(os.Args) < minArgs {
		usage()
		os.Exit(exitUsage)
	}

	if os.Args[1] == "version" {
		fmt.Println("pbx-lens " + version)

		return
	}

	run, ok := subcommands[os.Args[1]]
	if !ok {
		usage()
		os.Exit(exitUsage)
	}

	run(os.Args[minArgs:])
}

func usage() {
	fmt.Fprintln(
		os.Stderr,
		"usage: pbx-lens version | pbx-lens smoke [-db path] | pbx-lens ingest-cdr -db <dsn> <Master.csv> |"+
			" pbx-lens ingest-telnyx -db <dsn> [-key-file path] [-since 48h] [-direction outbound] [-limit N] |"+
			" pbx-lens refresh -db <dsn> [-key-file path] [-since 0] [-limit N] [-apply] |"+
			" pbx-lens ingest-webhook -db <dsn> <inbound.jsonl> |"+
			" pbx-lens ingest-agent -db <dsn> -dir /var/lib/telephony/recordings/transcripts |"+
			" pbx-lens serve -db <dsn> [-addr 127.0.0.1:8300] |"+
			" pbx-lens backup -db <dsn> -out <snapshot.db> |"+
			" pbx-lens identity-export -auth-db <identity.db> -out <users.json> |"+
			" pbx-lens purge -db <dsn> -max-age <duration> [-dry-run] |"+
			" pbx-lens catalog -o <dir> [-plain] |"+
			" pbx-lens simulate -dest <number> [-context <name>] [-when YYYY-MM-DDTHH:MM] [-var NAME=VALUE]... [-ivr-input <digits>] [-json] [-no-default-vars] <dialplan-dir>",
	)
}

// requireDB enforces the mandatory -db flag every index-opening subcommand
// shares.
func requireDB(fs *flag.FlagSet, db string) {
	if db == "" {
		fatal(errorfamily.NewRejection("lens.cli.missing_db", fs.Name()+" needs -db <dsn>"))
	}
}

// parseAndRequireDB is the index-opening subcommand prologue: parse args,
// then enforce the mandatory -db flag.
func parseAndRequireDB(fs *flag.FlagSet, db *string, args []string) {
	_ = fs.Parse(args)

	requireDB(fs, *db)
}

// requireAuthDB enforces the mandatory -auth-db flag of the identity-reading
// subcommand. It is deliberately not requireDB: the index's -db and the
// identity database are different files, and the identity opener creates
// its tables in whichever it is handed — the usage error must name the
// right one.
func requireAuthDB(fs *flag.FlagSet, authDB string) {
	if authDB == "" {
		fatal(errMissingAuthDB(fs.Name()))
	}
}

// requireOneArg enforces the single positional argument of the file-ingesting
// subcommands.
func requireOneArg(fs *flag.FlagSet, what string) {
	if fs.NArg() != 1 {
		fatal(errorfamily.NewRejection("lens.cli.bad_args", fs.Name()+" needs exactly one "+what))
	}
}

func printRejected(rejected []string) {
	for _, reason := range rejected {
		fmt.Println("  rejected:", reason)
	}
}

func fatal(err error) {
	os.Exit(fatalCode(err))
}

// fatalCode is the CLI boundary contract: family-classified errors take the
// library's sysexits mapping (Rejection/Conflict 1, Transient 75
// EX_TEMPFAIL — e.g. the projection-timeout fatal, Infrastructure 69,
// Corruption 65, Orchestration 70) plus the Wix What/Why/Fix message.
// Non-family errors keep the legacy one-line "pbx-lens:" output and exit 1:
// the registry fail-opens unclassified errors to Transient (75), and a
// plain bug must never teach a script "will pass on retry".
func fatalCode(err error) int {
	if _, ok := errors.AsType[errorfamily.Classified](err); ok {
		return errorfamily.HandleError(err)
	}

	fmt.Fprintln(os.Stderr, "pbx-lens:", err)

	return 1
}
