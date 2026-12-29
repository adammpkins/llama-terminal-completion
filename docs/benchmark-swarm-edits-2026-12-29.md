# Swarm edits: measured and postponed (2026-12-29)

**Question:** when several local models each change the code and a judge picks the best result, is that
better than one model alone?

**Answer:** not enough. It solved 27 of 30 tasks; Qwen 3.5 9B alone solved 26. In the first three rounds,
the amount planned at the start, both solved 13 of 15. The rule set before the run was that swarm edits
leave the release unless they beat one model alone.

## Results

| Task | Runs | Swarm | Qwen 3.5 9B alone | Gemma 4 12B alone |
|---|---|---|---|---|
| Fix a bug | 6 | 6 | 6 | 5 |
| Add a feature | 6 | 6 | 6 | 5 |
| Find and fix | 6 | 6 | 6 | 5 |
| Rename across files | 6 | 6 | 6 | 5 |
| Write from a specification | 6 | 3 | 2 | 1 |
| **Total** | **30** | **27** | **26** | **21** |

- The judge never picked a wrong result when a right one was there. It rarely had to choose: only two runs
  had one right and one wrong result that were both usable. It chose correctly in one. In the other it gave
  no usable answer and the first result, which was right, was kept.
- In the three failed runs neither model had solved the task, so a better judge or `--check` could not have
  helped.
- Gemma failed nine times: six times it reached the answer limit of 8192 tokens, twice it repeated
  `todo_write` until the run was stopped, and once it missed a place in the rename.

## How it was run

A DGX Spark with a private Ollama 0.40.21, the same model files as on the 16 GB PC, five tasks, six rounds,
three runs at a time. Gemma was the judge. A task counts as solved when its tests pass. The single-model
numbers are the candidates of the same runs. An average run took 294 seconds, but three ran at once, so
that is no measure of speed.

One set of five small Python tasks and two models is a small sample: a difference of one run is noise.

## What happens now

`lt swarm` stays read-only. The edit mode is kept on the branch `feature/swarm-edit-parked`.
Worth trying before a second measurement: models that fail in different ways, and a larger answer limit for
models that think.

## Looked into afterwards

The answers that reached the limit were not saved. In a repeat on the 16 GB PC they were almost all thinking,
not output. `lt` did not send that thinking back, so Gemma
thought the task through again after every tool call, 4,000 to 8,000 tokens each time, and sometimes went in
circles. Since then the thinking goes back until the turn is over, and a cut-off answer gets one more try with
more room. On the 16 GB PC Gemma solved the specification task in four of four runs that way; with the second
try alone it was one of three. That is too few runs for a rate, and the table above was not measured again.
