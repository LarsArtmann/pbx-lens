package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/pbx-lens/internal/backup"
)

// TestBackupErrorsTellTheOperatorWhatToDo renders the backup, purge, and
// retention errors through the same renderer fatalCode uses. The family
// fallback ("Check your input and try again") is wrong advice for a failed
// backup; every code here must say what happened, reassure about the source
// database where that is true, and name the next command. These sites'
// constructors attach no context keys, so their templates carry no
// placeholders: any brace in the output means the text drifted.
//
// Three errors are produced for real (an empty dsn, an empty -out, a Verify
// of an empty snapshot); the rest pin the template by building the error
// with the same constructor the site uses, because the site either exits
// through fatal or needs an I/O failure the stdlib test cannot inject.
func TestBackupErrorsTellTheOperatorWhatToDo(t *testing.T) {
	registerCLITemplates()

	missingDSNErr := backup.Snapshot(t.Context(), "", filepath.Join(t.TempDir(), "index.db"))
	if missingDSNErr == nil {
		t.Fatal("Snapshot without a dsn must fail")
	}

	missingOutErr := backup.Snapshot(t.Context(), "calls.db", "")
	if missingOutErr == nil {
		t.Fatal("Snapshot without an -out path must fail")
	}

	emptySnapshotErr := backup.Verify(t.Context(), filepath.Join(t.TempDir(), "empty.db"))
	if emptySnapshotErr == nil {
		t.Fatal("Verify of an empty snapshot must fail")
	}

	tests := []struct {
		name  string
		code  string
		err   error
		exit  int
		wants []string
	}{
		{
			name: "missing -db",
			code: "lens.backup.missing_dsn",
			err:  missingDSNErr,
			exit: 1,
			wants: []string{
				"database path is missing",
				"pbx-lens backup -db <dsn> -out <snapshot.db>",
				"pbx-lens backup -h",
			},
		},
		{
			name: "missing -out",
			code: "lens.backup.missing_out",
			err:  missingOutErr,
			exit: 1,
			wants: []string{
				"snapshot path is missing",
				"Add -out <snapshot.db>",
				"pbx-lens backup -h",
			},
		},
		{
			name: "source database will not open",
			code: "lens.backup.open",
			err:  errorfamily.NewRejection("lens.backup.open", "opening calls.db: driver refused the dsn"),
			exit: 1,
			wants: []string{
				"could not open the source database",
				"Check the -db path and DSN",
			},
		},
		{
			name: "snapshot copy failed",
			code: "lens.backup.vacuum",
			err:  errorfamily.NewRejection("lens.backup.vacuum", "snapshotting calls.db: disk full"),
			exit: 1,
			wants: []string{
				"snapshot copy of the call index could not be written",
				"free disk space beside -out",
			},
		},
		{
			name: "staging fsync failed",
			code: "lens.backup.sync",
			err:  errorfamily.NewRejection("lens.backup.sync", "syncing index.db.tmp-4242: input/output error"),
			exit: 1,
			wants: []string{
				"staged snapshot could not be flushed to disk",
				"free space and health of the disk holding -out",
			},
		},
		{
			name: "rename into place failed",
			code: "lens.backup.publish",
			err:  errorfamily.NewRejection("lens.backup.publish", "publishing index.db: permission denied"),
			exit: 1,
			wants: []string{
				"could not be moved into place",
				"-out directory exists and is writable",
			},
		},
		{
			name: "directory fsync failed",
			code: "lens.backup.sync_dir",
			err:  errorfamily.NewRejection("lens.backup.sync_dir", "syncing index.db directory: input/output error"),
			exit: 1,
			wants: []string{
				"directory entry could not be flushed to disk",
				"rewrite and re-flush the snapshot",
			},
		},
		{
			name: "snapshot will not open for verify",
			code: "lens.backup.verify_open",
			err:  errorfamily.NewRejection("lens.backup.verify_open", "opening index.db: permission denied"),
			exit: 1,
			wants: []string{
				"could not be opened for verification",
				"-out path and its permissions",
			},
		},
		{
			name: "integrity check errored",
			code: "lens.backup.verify_integrity",
			err: errorfamily.NewRejection(
				"lens.backup.verify_integrity",
				"integrity check index.db: page read failed",
			),
			exit: 1,
			wants: []string{
				"failed the sqlite integrity check",
				"to replace it",
			},
		},
		{
			name: "integrity check reports damage",
			code: "lens.backup.verify_corrupt",
			err: errorfamily.NewRejection(
				"lens.backup.verify_corrupt",
				"snapshot index.db failed integrity_check: bad page",
			),
			exit: 1,
			wants: []string{
				"corrupt and must not be used for staging",
				"keep the last known-good one",
			},
		},
		{
			name: "schema unreadable",
			code: "lens.backup.verify_schema",
			err:  errorfamily.NewRejection("lens.backup.verify_schema", "schema check index.db: query failed"),
			exit: 1,
			wants: []string{
				"table list could not be read",
				"write a fresh snapshot",
			},
		},
		{
			name: "snapshot holds no tables",
			code: "lens.backup.verify_empty",
			err:  emptySnapshotErr,
			exit: 1,
			wants: []string{
				"contains no tables",
				"nothing else writes to the -out path",
			},
		},
		{
			name: "missing -max-age",
			code: "lens.purge.missing_max_age",
			err: errorfamily.NewRejection(
				"lens.purge.missing_max_age",
				"purge needs -max-age <duration> (e.g. 720h, 2160h); retention must be explicit",
			),
			exit: 1,
			wants: []string{
				"retention window is missing",
				"pbx-lens purge -db <dsn> -max-age 2160h",
				"pbx-lens purge -h",
			},
		},
		{
			name: "bad -max-age",
			code: "lens.purge.bad_max_age",
			err: errorfamily.NewRejection(
				"lens.purge.bad_max_age",
				`-max-age "90" must be a positive Go duration (e.g. 720h, 2160h)`,
			),
			exit: 1,
			wants: []string{
				"not a positive Go duration",
				"add -dry-run to preview",
			},
		},
		{
			name: "over-age scan failed",
			code: "lens.retention.overage_scan_failed",
			err:  errorfamily.NewTransient("lens.retention.overage_scan_failed", "over-age scan failed"),
			exit: 75,
			wants: []string{
				"scan for indexed calls older than the retention window failed",
				"start with pbx-lens purge -db <dsn> -max-age <duration> -dry-run",
			},
		},
		{
			name: "oldest-view scan failed",
			code: "lens.retention.oldest_scan_failed",
			err:  errorfamily.NewTransient("lens.retention.oldest_scan_failed", "oldest-view scan failed"),
			exit: 75,
			wants: []string{
				"scan for the oldest indexed call failed",
				"check the index database",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertRenderedTemplate(t, test.err, test.code, test.exit, test.wants)
		})
	}
}

// assertRenderedTemplate renders one error the way the CLI does and pins
// what the operator sees: the code's own template, never the family default
// and never an unfilled placeholder.
func assertRenderedTemplate(t *testing.T, err error, code string, exit int, wants []string) {
	t.Helper()

	if got := errorfamily.Code(err); got != code {
		t.Errorf("error code = %q, want %q", got, code)
	}

	var console bytes.Buffer

	if got := errorfamily.HandleErrorWithConfig(
		err,
		errorfamily.HandleConfig{Output: &console},
	); got != exit {
		t.Errorf("exit code = %d, want %d", got, exit)
	}

	rendered := console.String()

	for _, want := range wants {
		if !strings.Contains(rendered, want) {
			t.Errorf("console text lacks %q:\n%s", want, rendered)
		}
	}

	for _, fallback := range []string{
		"Check your input and try again",
		"Wait a moment and try again",
		"Error: ",
	} {
		if strings.Contains(rendered, fallback) {
			t.Errorf("console text fell back to the family default (%q):\n%s", fallback, rendered)
		}
	}

	if strings.ContainsAny(rendered, "{}") {
		t.Errorf("console text carries an unfilled placeholder (these sites attach no context):\n%s", rendered)
	}
}
