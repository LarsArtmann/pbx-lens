# Dialplan simulator

## What the simulator does

The simulator dry-runs one call through a directory of generated FreeSWITCH dialplan XML. `dialplan.Load` reads and parses the directory and refuses a wrong path or a directory without XML. `(*Dialplan).Request` turns typed operator input (`SimulateInput`: destination, context, time as text, channel variables, IVR digit) into an engine `Request`, or fails as an input error (`lens.dialplan.bad_time`, `lens.dialplan.bad_context`). `Simulate` walks the matched extensions, follows transfers (up to `MaxTransferDepth` = 8) and reports one `Result`: the matched extensions, the trace in order, one outcome and the channel variables after the run.

The outcome is one of ten kinds (`internal/dialplan/outcome.go`): `bridge` (with extension, PSTN or raw targets), `voicemail`, `fax`, `ivr`, `hangup`, `echo`, `conference`, `parked`, `unallocated` and `error`.

Three surfaces share one engine and one result:

- The verb `pbx-lens simulate` (`cmd/pbx-lens/simulate.go`), which prints text or, with `-json`, the JSON document.
- The page `GET /simulate` (`internal/web/simulate.go`), a plain form that shows the same text, or the JSON with the `json=on` box.
- The shared text report `Report` (`internal/dialplan/report.go`), which both surfaces print.

The JSON document is `Result.WriteJSON` (`internal/dialplan/simulate.go`); `TestResultJSONMatchesTheDocumentedShape` pins its shape.

## Differences from the Python simulator

Source of truth: the appendix of the retire-Python-apps train report of 2026-12-11, archived in the telephony stack repository (LarsArtmann/nix-international-telephony, `docs/status/archived/2026-12-11_15-28_retire-python-apps-into-go-apps-train-engine-green-nothing-committed.md`), each row checked against `internal/dialplan`.

| #  | Case                                                                                                                                   | Python simulator                                     | Go engine                                                                                                        | Why                                                                                |
| -- | -------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| 1  | A failing condition carries an anti-action                                                                                             | Refuses ("anti-action conditions are not supported") | Collects the anti-action, then the break rule applies (`TestSimulateAntiActionsRunWhenTheirConditionFails`)      | The engine runs anti-actions                                                       |
| 2  | Actions collected before a failing on-false condition                                                                                  | Discarded; the extension counts as not matched       | Kept; the extension applies with what it collected (`TestSimulateKeepsActionsCollectedBeforeAFailingCondition`)  | The engine applies an extension that holds any action                              |
| 3  | `break` value                                                                                                                          | Exact match                                          | Case-insensitive (`TestSimulateBreakRules`)                                                                      | The engine compares without case                                                   |
| 4  | A time attribute the simulator does not read (`year`, `yday`, `week`, `mweek`, `minute-of-day`, `hour12`, `mipm`, `time-of-day`, `tz`) | Silently ignored                                     | Refused when the condition is evaluated (`TestSimulateRefusesWhatItCannotModel`)                                 | Never a silent wrong answer                                                        |
| 5  | Unreadable time range (`hour=">9"`)                                                                                                    | Traceback (ValueError)                               | Refused with a dialplan error (`TestSimulateRefusesWhatItCannotModel`)                                           |                                                                                    |
| 6  | Invalid regular expression                                                                                                             | Traceback (re.error)                                 | Refused when the condition is evaluated (`TestSimulateRefusesWhatItCannotModel`)                                 |                                                                                    |
| 7  | `transfer` with empty data                                                                                                             | Traceback (IndexError)                               | Reported outcome: a transfer names no destination (`TestSimulateTransferWithoutDataIsReported`)                  |                                                                                    |
| 8  | `voicemail` with empty data                                                                                                            | Traceback (IndexError)                               | Refused with a dialplan error (`TestSimulateUnsupportedApplicationIsADialplanError`)                             |                                                                                    |
| 9  | `unknown` outcome                                                                                                                      | In the code, unreachable                             | Removed                                                                                                          | Unreachable states are not modelled                                                |
| 10 | `variables` JSON key order                                                                                                             | Insertion order                                      | Sorted                                                                                                           | `encoding/json` sorts map keys                                                     |
| 11 | CLI exit code on error                                                                                                                 | 2                                                    | Family mapping (`Rejection` 1, `Corruption` 65) via `fatalCode`                                                  | The pbx-lens CLI contract                                                          |
| 12 | Missing dialplan directory or no XML under it                                                                                          | DialplanError                                        | Rejection (an input error, `TestLoadRefusesADirectoryWithoutDialplan`, `TestSimulateRejectsUnreadableDialplans`) | A wrong path is operator input                                                     |
| 13 | A trailing newline after the instant                                                                                                   | Accepted                                             | Rejected (`TestParseWhenRejectsImpossibleInstantsAsInputErrors`)                                                 | The shape is strict                                                                |
| 14 | Year 0000                                                                                                                              | Accepted (Python 3.14.10, probed)                    | Rejected (`TestParseWhenRejectsImpossibleInstantsAsInputErrors`)                                                 | Decided 2026-12-11, recorded in the train's 22-31 report: year 0000 stays rejected |

## Text contract

`Report` prints one line per step, and the verb prints it verbatim. The ending line names the outcome kind in words, one shape per kind, pinned by `TestSimulateTextRendersEveryOutcomeEnding` in `cmd/pbx-lens/simulate_test.go`:

- `=> echo test`
- `=> hangup (CALL_REJECTED)`
- `=> conference room`
- `=> parked`
- `=> fax /tmp/fax.tif`
- `=> voicemail (default, box 1000)`
- `=> IVR menu main (input: 2)`
- `=> ring 2000` (one line per bridge target; PSTN targets print `=> PSTN <number> via <gateway>`)
- `=> unallocated (no route for 9999)`
- `=> error (transfer chain too deep)`

The endings the Python tool printed as raw JSON are words now. `pbx-lens simulate -json` and the page's `json=on` box answer with the JSON document instead (`Result.WriteJSON`, one trailing newline).
