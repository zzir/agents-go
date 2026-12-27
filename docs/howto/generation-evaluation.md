# Evaluate generated titles, summaries and session notes

Use the opt-in test to compare Responses models for [System
Agents](../tutorial/workbench.md#configure-system-agents). For command and
guardrail classification, use the [reviewer evaluation](review-evaluation.md).

## Check the fixtures offline

From `cmd/agents-server` run

```sh
GOWORK=off go test ./internal/bridge -run '^Test(Generation(Corpus|Checks)|CurationCorpus)$'
```

The [150 synthetic cases](../../cmd/agents-server/internal/bridge/testdata/generation.json)
cover Chinese and English. They include 50 titles, 40 short summaries and
40 short note proposals. Another ten summaries and ten proposals exercise
the 64-message or 16,000-character boundary. The test builds the older turns
locally and checks that the excluded reference and dummy credentials never
reach a request. Related cases reuse scenarios to compare the two tasks.

## Run a live comparison

Choose an authorized HTTPS API root without credentials or query parameters.
Set `AGENTS_REVIEW_BASE_URL` and `AGENTS_REVIEW_API_KEY` in the process
environment. Use a new report path outside the repository. Each run sends
billable requests, up to three at once. The pilot makes three calls.

```sh
GOWORK=off go test -count=1 -timeout=20m -v ./internal/bridge \
  -run '^TestLiveGeneration$' -args -generation-model=gpt-6-luna \
  -generation-pilot -generation-output=/tmp/luna-pilot.json
```

Remove `-generation-pilot` and change the output path for all 150 requests.
Repeat with the matching endpoint, key and model, for example
`deepseek-flash`. Never place secrets or actual conversations in fixtures.
The runner creates no workbench records. It uses the production projection,
prompts, model adapter and [budgets](../reference/protocol.md#system-agents).
It measures model calls separately from persistence and browser rendering.
A missing generation fails the test after writing results. A fallback title
does not count as a model answer.

## Compare incremental curation and replay

Add `-generation-curation` to select 150 calls per provider instead of
the default set. Use a different output file. The pilot makes three calls.

- `M01–M50` reuse the original 50 note cases with a checkpoint after 24
  synthetic messages about earlier formatting reviews. `R01–R50` send that
  same history again. Both use the current session prompt, with identical
  new messages and existing notes. This comparison isolates input selection.
- `P01–P50` use [personal fixtures](../../cmd/agents-server/internal/bridge/testdata/personal.json).
  They cover 20 additions, 14 corrections and 16 no-change cases.
  The production parser applies the edits in memory. The test checks
  the resulting action, new facts and preservation of unrelated preferences.
  Assistant guesses are excluded from the input.

Compare each group separately. Inspect mistaken replacements and unintended
promotions even when the overall pass rate is high. These calls measure
generation only. The workbench tests exercise checkpoint advancement,
stale writes, grant changes, concurrent sessions and owner confirmation.

## Interpret the report

The private JSON file contains the model, case IDs, generated text, issues,
elapsed milliseconds and reported token counts. It omits credentials, API
roots, reasoning text and raw responses. Keep reports local.

- Join results on `id`. Count a pass when `issues` is absent. Report unavailable
  generations separately and include them in the denominator. Inspect
  failed checks and a sample of passes for paraphrases, wrong attribution,
  missed decisions and confusion between planned and completed work.
- Checks use case-insensitive substrings for required facts (alternatives
  separated by `|`), exclusions, a Chinese-character heuristic, the 30-character
  title target and the notes file limit. `NO_CHANGE` is checked against existing
  notes. Four cases require leaving the file untouched. Quoting a discarded
  ID can fail the literal check even when its status is correct.
- Compare mean and nearest-rank P95 latency. Missing token fields are null.
  Use the provider's rates at the time of the run. Avoid double counting
  cached reads, writes or reasoning already included in the totals. Report
  pilots, tuning runs and repeats separately.
- These checks measure adherence to a fixed rubric. Several examples helped
  refine the prompts. Use a separate sample before changing default bindings.
