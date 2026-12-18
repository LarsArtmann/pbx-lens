#!/usr/bin/env bash
# check-vendor-hash-refusal.sh — pin the update-vendor-hash app's
# entry-refusal on an already-poisoned vendorHash.nix, and fail loudly
# when any hash slot in the LIVE tree holds a placeholder.
#
# Why this exists (2026-11-21, webphone 07-44 report §e-3): the app's
# EXIT trap restores the pre-run state on ANY failure — when the
# committed pin already holds the sentinel placeholder, a failed probe
# run "restores" the poison and the log reads confusingly. The app now
# refuses at entry unless UPDATE_VENDOR_HASH_ALLOW_SENTINEL=1 (the
# deliberate-repair override that skips backup/restore entirely). This
# script proves the refusal still bites: it runs the REAL app binary
# against a fixture git repo whose committed vendorHash.nix holds the
# fake and asserts the refusal message plus a nonzero exit. The
# override arm is deliberately NOT exercised here — it proceeds to a
# real probe build, too heavy for a check; the refusal is the safety
# surface this pins.
#
# Why the live scan exists (2026-12-18): the hash-sweep commits have
# blanked THREE slots repeatedly (2026-12-02 both cqrs-lint slots,
# 304a4ed; 2026-12-16 again, 336d94e; then the root hash was
# cross-overwritten INTO cqrs-lint's own slot, bd73940 — the
# flake.nix:158-162 comment class). vendorHash.nix was guarded by the
# app's entry refusal, but flake.nix's cqrs-lint source hash and its
# OWN vendorHash had NO guard: a poisoned pair sat committed at HEAD
# until a devShell build surfaced it. The static scan below fails
# loudly when either slot holds a sentinel/fake/empty hash, before the
# fixture run.
#
# `--self-test` plants poisoned fixture trees and asserts the scan
# catches every shape (and passes a clean tree); it never runs nix.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"

# Placeholder shapes seen in the wild (the 2026-12-02 / 2026-12-16
# sweeps wrote the AAAA sentinel; older repairs planted lib.fakeHash):
# the key-anchored pattern cannot false-positive on prose or code that
# merely mentions hashes (the comment at flake.nix:161, the app's own
# grep pattern string).
flake_poison='(hash|vendorHash)[[:space:]]*=[[:space:]]*(""[[:space:]]*;?[[:space:]]*$|"(sha256-[A0]{20,}=)"|lib\.fakeHash|lib\.fakeSha256)'
file_poison='"sha256-[A0]{20,}="|lib\.fakeHash|lib\.fakeSha256|^[[:space:]]*""[[:space:]]*$'

# scan_hash_slots <dir> — print every poisoned slot as file:line and
# return nonzero when any is found. Scans flake.nix's hash KEY
# assignments and the whole of vendorHash.nix (a bare string file).
scan_hash_slots() {
	local dir="$1" found="" out
	if [ -f "$dir/flake.nix" ]; then
		out="$(grep -nE "$flake_poison" "$dir/flake.nix" 2>/dev/null || true)"
		[ -n "$out" ] && found+="$out"$'\n'
	fi
	if [ -f "$dir/vendorHash.nix" ]; then
		out="$(grep -nE "$file_poison" "$dir/vendorHash.nix" 2>/dev/null || true)"
		[ -n "$out" ] && found+="$out"$'\n'
	fi
	if [ -n "$found" ]; then
		printf '%s' "$found"
		return 1
	fi
	return 0
}

# The live-tree scan runs FIRST on every invocation — the app refusal
# below only proves vendorHash.nix's guard; this proves the flake's.
if live="$(scan_hash_slots "$root")"; then
	echo "PASS: live hash slots hold real hashes (flake.nix + vendorHash.nix)"
else
	echo "FAIL: placeholder hash committed in the live tree — the flake build WILL die at the FOD:" >&2
	printf '%s\n' "$live" | sed 's/^/  /' >&2
	echo "Fix: surface the real value with \`nix develop -c echo ok\` (the mismatch prints got:)," >&2
	echo "or repair the root pin with \`nix run .#update-vendor-hash\` on a CLEAN tree." >&2
	exit 1
fi

if [ "${1:-}" = "--self-test" ]; then
	dir="$(mktemp -d)"
	trap 'rm -rf "${dir:-}"' EXIT

	clean_flake='{
  cqrs = pkgs.buildGoModule {
    hash = "sha256-BH3IGPqOie1RLaxATrWtnsbCpXVv3iEgKLHRR5Tlv+Y=";
    vendorHash = "sha256-jTwZn/TZJZ22iSwmLRHG/Hc9lE6L9O6fncmKxkiriNE=";
  };
}'
	plant() {
		rm -rf "$dir"
		mkdir -p "$dir"
		printf '%s\n' "$clean_flake" >"$dir/flake.nix"
		printf '"sha256-20kJdis32H1ndNjUCeF4/5menzkwNh2ZRrnq+T4coPA="\n' >"$dir/vendorHash.nix"
	}
	expect_clean() {
		if scan_hash_slots "$dir" >/dev/null 2>&1; then
			echo "PASS: $1"
		else
			echo "FAIL: $1" >&2
			return 1
		fi
	}
	expect_poison() {
		if scan_hash_slots "$dir" >/dev/null 2>&1; then
			echo "FAIL: scan missed $1" >&2
			return 1
		fi
		echo "PASS: caught $1"
	}

	failures=0

	plant
	expect_clean "the clean fixture tree" || failures=$((failures + 1))

	plant
	sed -i 's|hash = "sha256-BH3IGPqOie1RLaxATrWtnsbCpXVv3iEgKLHRR5Tlv+Y="|hash = "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="|' "$dir/flake.nix"
	expect_poison "the AAAA sentinel in flake.nix hash" || failures=$((failures + 1))

	plant
	sed -i 's|vendorHash = "sha256-jTwZn/TZJZ22iSwmLRHG/Hc9lE6L9O6fncmKxkiriNE="|vendorHash = "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="|' "$dir/flake.nix"
	expect_poison "the AAAA sentinel in flake.nix vendorHash" || failures=$((failures + 1))

	plant
	sed -i 's|hash = "sha256-BH3IGPqOie1RLaxATrWtnsbCpXVv3iEgKLHRR5Tlv+Y="|hash = lib.fakeHash|' "$dir/flake.nix"
	expect_poison "lib.fakeHash in flake.nix hash" || failures=$((failures + 1))

	plant
	sed -i 's|hash = "sha256-BH3IGPqOie1RLaxATrWtnsbCpXVv3iEgKLHRR5Tlv+Y="|hash = ""|' "$dir/flake.nix"
	expect_poison "an empty-string flake.nix hash" || failures=$((failures + 1))

	plant
	sed -i 's|vendorHash = "sha256-jTwZn/TZJZ22iSwmLRHG/Hc9lE6L9O6fncmKxkiriNE="|vendorHash = lib.fakeSha256|' "$dir/flake.nix"
	expect_poison "lib.fakeSha256 in flake.nix vendorHash" || failures=$((failures + 1))

	plant
	printf '"sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="\n' >"$dir/vendorHash.nix"
	expect_poison "the AAAA sentinel in vendorHash.nix" || failures=$((failures + 1))

	plant
	printf '""\n' >"$dir/vendorHash.nix"
	expect_poison "an empty vendorHash.nix" || failures=$((failures + 1))

	plant
	printf '%s\n' '# prose mentioning vendorHash (3I97v…) and the app grep pattern "sha256-[A0]{20,}="' >"$dir/flake.nix"
	expect_clean "comment prose is not a false positive" || failures=$((failures + 1))

	if [ "$failures" -ne 0 ]; then
		echo "check-vendor-hash-refusal --self-test: $failures failure(s)" >&2
		exit 1
	fi
	echo "check-vendor-hash-refusal --self-test: all checks passed"
	exit 0
fi

# The app is not a derivation attr, so `nix build` cannot target it —
# `nix run` realizes the writeShellApplication wrapper and executes it
# with the fixture repo as cwd, propagating its exit status.
app_ref="$root#update-vendor-hash"

dir="$(mktemp -d)"
trap 'rm -rf "${dir:-}"' EXIT

git -C "$dir" init -q
git -C "$dir" config user.email fixture@invalid
git -C "$dir" config user.name fixture
printf '"%s"\n' "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" >"$dir/vendorHash.nix"
printf 'module fixture\n' >"$dir/go.mod"
git -C "$dir" add vendorHash.nix go.mod
git -C "$dir" commit -qm "fixture: poisoned pin"

set +e
out="$(cd "$dir" && nix run "$app_ref" 2>&1)"
rc=$?
set -e

failures=0
if [ "$rc" -eq 0 ]; then
	echo "FAIL: the app accepted an already-poisoned vendorHash.nix (exit 0)" >&2
	failures=$((failures + 1))
elif ! grep -q "sentinel placeholder" <<<"$out"; then
	echo "FAIL: nonzero exit but the refusal message is missing; output:" >&2
	printf '%s\n' "$out" >&2
	failures=$((failures + 1))
else
	echo "PASS: poisoned pin refused at entry with the actionable message"
fi

if [ -e "$dir/vendorHash.nix.bak" ]; then
	echo "FAIL: the refusal path created a .bak (it must not touch anything before refusing)" >&2
	failures=$((failures + 1))
else
	echo "PASS: refusal path left the tree untouched"
fi

if [ "$failures" -ne 0 ]; then
	echo "check-vendor-hash-refusal: $failures failure(s)" >&2
	exit 1
fi
echo "check-vendor-hash-refusal: all checks passed"
