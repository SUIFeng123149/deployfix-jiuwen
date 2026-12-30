# KB Known-Item Smoke Fixture

`known-item.jsonl` is a retrieval plumbing baseline, not a human relevance set.

## Current Human Evaluation Set

`human-labeled.jsonl` is the canonical human-labeled retrieval set for the
installed Community Corpus:

- 10 answerable queries, each linked to one GitHub Issue;
- 5 confirmed no-answer queries, each explicitly labeled with `no_answer: true`;
- every record marked `source: "human"`.

Run it from `src`:

```powershell
go run ./cmd/kb-eval `
  --db "$env:USERPROFILE\deployfix-data\kb\kb.db" `
  --queries ./testdata/kb-eval/human-labeled.jsonl `
  --top-k 5
```

`human-answerable.jsonl` contains the confirmed answerable half only.
`ai-prelabel.jsonl` and `ai-prelabel.answer-key.md` preserve the AI draft and
Chinese review notes; they are not human ground truth. `no-answer-review.md`
records how the five no-answer cases were reviewed.

## Infrastructure Layered Evaluation

`infrastructure-layered-2026-12-20.jsonl` is the frozen positive half for the
infrastructure repositories added on 2026-12-20. It contains two
`source: "ai_corpus_verified"` questions for each of 12 repositories. The MySQL
source corpus has no matching `skip-grant-tables` or `caching_sha2_password`
Issue, so the harness has no invented MySQL positive label; it appears in the
paired negative and abstention path instead. Each positive label points to a
GitHub Issue URL present in the installed corpus, and each evidence note
identifies the matching text in that indexed document. These labels were
verified by reading the indexed corpus; they are not human gold labels.

Pair it with `infrastructure-layered-negative-2026-12-20.jsonl` for a
24 positive + 14 negative layered run. After freezing these fixtures, do not
rewrite failed questions based on that run. Report raw Recall@K, MRR, correct
abstention, and answerable abstention separately. The pair measures the selected
infrastructure corpus and does not establish general deployment coverage or turn
the negative set into human ground truth.

The first frozen read-only run on the installed 10,410-chunk corpus produced
positive Recall@5 `0.9583` and MRR `0.9583` (23/24), with 2 answerable queries
withheld by the entry gate. The negative run had 14/14 raw weak hits and 14/14
correct entry-level abstentions. The two failures were retained rather than
relabelled: the cert-manager target ranked first but was withheld at 10/12
coverage, and the Jenkins target was outside top 5. See
`docs/archive/kb-retrieval-audit.md` §11.13 for latency, threshold diagnostics,
and database non-mutation evidence.

**中文提示：** 这部分是给脚本和复核流程看的字段说明，不要求逐句阅读。实际使用只需
看 `human-labeled.jsonl`、两处 25 条中文复核表，以及命令输出的三项弃答指标。

## Fresh Rule-Blind Acceptance

`no-answer-blind-2026-12-20.jsonl` is a frozen-rule acceptance set created after
the 85% document-level coverage rule and current production thresholds were
fixed. It contains 26 near-topic no-answer queries across 13 repositories not
present in the earlier calibration, holdout, edge, or human-label fixtures.
Every item is marked `source: "ai_web_verified"` and links a public mechanism
reference, but this is AI/web verification, not a human gold label.

Run it only after freezing the rule. Do not tune terms, thresholds, or weights
from individual results. The collection tests whether the fixed abstention rule
generalizes to a new, independently generated challenge set.

## Prospective Answerability Holdout

`answerability-holdout-2026-12-21.jsonl` is a mixed 16 positive + 16 no-answer
set for the installed corpus. All positive targets are canonical GitHub Issue
URLs present in `kb.db`. The first revision reused historical fixture targets;
those 11 labels were replaced before the first run so that the only repeated
positive targets are the five newly selected Issue URLs that had not previously
been inspected. The set is marked `source: "ai_web_corpus_verified"` because
the question and evidence were checked against the indexed Issue text, not by a
human labeler.

Freeze the fixture SHA-256 and database fingerprint before running it. Run the
combined file once, retain every result, and do not rewrite questions, labels,
thresholds, or corpus data from that run. Any subsequent rule change requires a
new prospective set rather than iterating against this one.

## Selective Abstention Calibration

`no-answer-calibration.jsonl` contains 25 near-topic questions reserved for
comparing abstention rules. `no-answer-holdout.jsonl` contains a disjoint set
of 25 questions reserved for final acceptance. Both are marked
`source: "ai_web_verified"`: public Issue/PR or official documentation was
checked, and the installed `kb.db` was checked for the same complete failure
combination. They are not part of the canonical `source: "human"` set, and
matching only a product name or one mechanism keyword does not count as an
answer.

The evaluator reports `would_abstain` separately from the raw retrieval result.
The frozen rule requires at least two matched query terms and at least 85%
query-term coverage in the first distinct document, aggregating all returned
chunks for that document. It permits at most one missing interior content term;
numeric/version fragments must match exactly. This replaced the earlier
`> 2/3` boundary.
Coverage uses the same sanitized terms sent to production FTS5, not a separate
diagnostic tokenizer. No BM25 score-gap threshold is applied. The 85% threshold
also permits at most one missing interior content term, so it is not a pure
coverage cutoff.

The same `kb.IsWeakEvidence` rule now gates the local knowledge-base production
entrypoints. `kb_search` and `kb search` withhold a low-coverage `any_terms`
candidate rather than listing it as answer evidence. Strict `all_terms` hits,
signature case fast-path results, and high-coverage OR candidates are unchanged;
high-coverage OR results remain labeled as weak evidence. This gate does not
change project-specific live GitHub Issue lookup.

The evaluator still reports raw retrieval false positives because it measures
the `KnowledgeBase.Search` result before the entrypoint gate. Report raw
retrieval and user-visible answer evidence as separate layers, not as the same
metric.

Holdout discipline: do not choose terms, coverage thresholds, or score-gap
cutoffs from per-query holdout results. Freeze the rule on the confirmed
answerable set and calibration set, then run the holdout once for acceptance.
The initial holdout baseline was already inspected during corpus assessment, so
the current holdout result must be documented as a process deviation rather
than presented as an untouched first-look estimate.

The earlier web-verified holdout was flagged for abstention 25 of 25. On the
new 26-query blind set, all 26 raw searches still returned weak candidates, but
the frozen evidence gate correctly withheld all 26. This is an acceptance
observation only. Nearest-rank latency on Windows was p50 `17.697 ms` and p95
`24.546 ms` for the 26-query run, measured after opening the installed database.

`human-answer-06` has its answer split across multiple returned chunks. It
therefore must be evaluated after aggregating every chunk belonging to the
first document; checking only the first chunk incorrectly rejects a valid
answer.

## Resolution-Aware Comment Ranking

Issue-comment text is marked with `[GitHub Issue comments] (untrusted evidence)`.
After RRF fusion and before optional reranking, production search applies a
conservative tie-breaker: it compares adjacent hits whose scores differ by at
most 2% of the stronger score, and a hit carrying explicit resolution language
in the comment section can move ahead of at most one adjacent unresolved hit per
left-to-right pass. This prevents one resolved hit from leapfrogging a run of
higher-ranked unresolved hits. The marker recognizes phrases such as `fixed`,
`resolved`, `workaround`, `upgrade to`, `修复`, `已解决`, and `绕过`. Direct
negations such as `not fixed`, `not resolved`, `未修复`, and `未解决` do not
count. Comment presence alone is ignored, and language in the Issue body does
not trigger the tie-breaker.

The two-percent relative tolerance is intentional. Production RRF scores are
positive and change with rank and route weight; a small relative band admits
adjacent near-ties while preserving a materially stronger exact body match.
The adjacent comparison is deterministic and stable, preserves every hit, and
does not change strict-versus-OR selection or abstention thresholds. Resolution
language is only a heuristic ranking hint, not semantic proof that the hit
answers the query, so resolution-aware retrieval still requires a frozen labeled
evaluation before claiming improvement.

## Edge-Case And Latency Regression

`edge-cases.jsonl` is a regression probe for two- and three-character Chinese
queries, short version fragments, mixed Chinese/English queries, ports, and
hyphenated project names. Its records are marked `no_answer` only because this
repository does not have manually verified labels for those exact queries; a
returned raw candidate is therefore a retrieval observation, not proof that an
answer exists. The fixture must not be used to tune abstention.

`kb-eval` now records each query latency and reports nearest-rank p50/p95 for
the whole run. Warm the installed database before comparing numbers, and record
the operating system and query count alongside any published latency result.

## Optional API Vector Retrieval

Vector retrieval is off by default. The Go backend uses an OpenAI-compatible
`POST /embeddings` endpoint, stores float64 vectors in `kb_vectors` inside the
same `kb.db`, and fuses dense and BM25 results with the existing RRF settings.
Configure `[embedding].mode = "api"`, `api_base`, and `api_model`, then set
`[kb].vector = true`. Remote endpoints require `DEPLOYFIX_EMBED_KEY` or
`[embedding].api_key`; loopback endpoints such as Ollama on `127.0.0.1` or
`localhost` may omit the key.
Run `deployfix kb reindex` with `DEPLOYFIX_KB_ALLOW_WRITE=1` to build vectors.

Integration tests verify the request shape, model isolation, transactional
writes, same-connection FTS/vector updates, and rebuild gating. A real
`bge-m3:latest` run is documented in the retrieval audit; it did not justify
turning vector retrieval on by default.

## Known-Item Smoke Baseline

- `source: "known_item_smoke"` queries use terms copied from known indexed cases.
- `relevant_doc_urls` can label GitHub Issue or README documents by canonical URL.
- `source: "synthetic_no_answer"` queries probe clearly absent, synthetic phrases.
- Its metrics only show whether the production search path can retrieve known items.
- It must not be used to tune abstention or claimed as semantic relevance.

Run from `src`:

```powershell
go run ./cmd/kb-eval --db "$env:USERPROFILE\deployfix-data\kb\kb.db" --queries ./testdata/kb-eval/known-item.jsonl --top-k 5
```

The fixture deliberately pairs this top-k with five same-project Flink cases.
Changing top-k also changes which known items are observable, so rerun and
record the cutoff instead of comparing different cutoffs as if they were equal.

The evaluator opens the database through the production read-only SQLite path and
does not modify `kb.db`.

Document-label example:

```json
{"id":"issue-1","query":"docker compose healthcheck unhealthy","relevant_doc_urls":["https://github.com/docker/compose/issues/14585"],"evidence":"Known issue title","source":"github_issue_known_item_smoke"}
```

Case labels (`relevant_case_ids`) and document labels (`relevant_doc_urls`) may be
combined. Each case or document contributes one ranking position regardless of how
many chunks matched. At least one label is required unless `no_answer: true` is
explicitly set.
