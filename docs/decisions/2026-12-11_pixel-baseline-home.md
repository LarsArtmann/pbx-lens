# Owner Decision - pixel baseline home: committed corpus (2026-12-11)

**Decision: the durable home for UI screenshot baselines is a COMMITTED
corpus in the repo under `scripts/baselines/pixels/<gen>/`, regenerated
deliberately and never silently rotated; the machine-local
`~/lens-baselines/<gen>/` practice is retired as the authority.**

1. **Facts (verified in source).** `scripts/screenshot-probe.js` accepts
   ANY directory today: `--save-baseline <dir>` copies the sweep out and
   `--diff <dir>` compares against it alert-only (never a gate), with
   `--tolerance` (default 0.05%) and the `--volatile-px` time-text budget
   (default 128; the measured same-session churn is the footer "Updated"
   stamp and RelativeTime chips, <=81 px). `scripts/verify-all.sh` wires
   the diff into the lane via `LENS_DIFF_BASELINE=<dir>` or the
   `--baseline <dir>` flag (flag wins), and warns when `internal/web` is
   newer than the baseline. No path is hardcoded anywhere;
   `~/lens-baselines/<gen>` is practiced convention only. The full sweep
   is 54 PNGs (scripts/README.md; v6 on disk matches).
2. **No script gap.** A committed corpus needs zero code change: save
   with `node scripts/screenshot-probe.js --save-baseline
   scripts/baselines/pixels/<gen>`, then
   `LENS_DIFF_BASELINE=scripts/baselines/pixels/<gen> bash scripts/verify-all.sh`.
   CI only sets the env var. Making the lane default to the corpus would
   be a later one-line default, not a gap.
3. **Why.** Durability: the machine corpus silently rotated through six
   generations (v1..v6, 2026-10-17 to 2026-11-12); a baseline can vanish
   with the machine or a temp cleanup. Reviewability: a gen-bump commit
   carries its PNGs, so intentional visual changes are reviewed in PRs.
   CI-portability: any runner checks out the corpus and sets one env var.
4. **Generation rules.** Bump the gen label on any intentional visual
   change, in the same commit as that change. Never overwrite a gen in
   place. Re-diff at 0 alerts before committing; an aged-baseline
   time-text alert is the refresh signal, not a regression.
5. **Costs.** Size: v4 is 2.9 MB / 42 PNGs and the newest sweep (v6) is
   3.8 MB / 54 PNGs, far under the ~20 MB bar, so the FULL corpus is
   committed and no reduced smoke corpus is needed. Each gen bump adds
   roughly 3-4 MB of mostly-opaque binary history; a few bumps a year is
   acceptable. Render nondeterminism: time text is absorbed by the
   volatile budget; fonts are the real risk, so generate with the same
   chromium and font stack you diff against, and treat font-mismatch
   alerts as environment noise for eyeballs.
6. **What stays machine-local: nothing durable.** Only scratch captures
   (`--out /tmp/...`) and throwaway diff runs. Existing
   `~/lens-baselines/v1..v6` remain history, not authority.

## Re-check trigger

If the committed corpus grows past ~20 MB, or PNG review in PRs proves
too noisy, switch to a reduced smoke corpus (one surface per
theme/viewport) and record the swap here.
