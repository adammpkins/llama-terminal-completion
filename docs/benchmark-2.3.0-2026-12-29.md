# Small models: 2.2.0 and 2.3.0 compared (2026-12-29)

`lt bench run --rounds 5` on one PC with a 16 GB graphics card, models served by Ollama with a 32k context window: Gemma 4 12B and Qwen 3.5 9B. The benchmark is the same for both versions, 55 runs per model and version. Cells show runs passed and the average seconds per run.

| Scenario | Gemma, 2.2.0 | Gemma, 2.3.0 | Qwen, 2.2.0 | Qwen, 2.3.0 |
| --- | --- | --- | --- | --- |
| happy_path | 5/5, 3.3 s | 5/5, 3.1 s | 5/5, 2.7 s | 5/5, 2.9 s |
| malformed_json | 5/5, 0.8 s | 5/5, 0.7 s | 5/5, 1.2 s | 5/5, 1.1 s |
| unknown_tool | 5/5, 7.1 s | 5/5, 4.2 s | 4/5, 21.7 s | 5/5, 6.1 s |
| truncation | 5/5, 3.1 s | 5/5, 9.2 s | 5/5, 3.6 s | 5/5, 7.9 s |
| no_convergence | 5/5, 3.8 s | 5/5, 3.9 s | 5/5, 4.0 s | 5/5, 4.1 s |
| false_call | 5/5, 1.5 s | 5/5, 1.4 s | 5/5, 1.2 s | 5/5, 1.2 s |
| long_file | 0/5, 10.8 s | 4/5, 7.3 s | 0/5, 23.2 s | 5/5, 4.2 s |
| long_output | 1/5, 92.4 s | 5/5, 5.1 s | 5/5, 5.2 s | 5/5, 3.9 s |
| edit_tabs | 5/5, 4.6 s | 5/5, 4.3 s | 5/5, 4.8 s | 5/5, 4.7 s |
| edit_trailing_spaces | 5/5, 9.3 s | 5/5, 8.8 s | 5/5, 5.8 s | 5/5, 7.1 s |
| edit_two_files | 5/5, 7.2 s | 5/5, 7.2 s | 5/5, 7.1 s | 5/5, 6.2 s |
| **All** | 46/55, 13.1 s | 54/55, 5.0 s | 49/55, 7.3 s | 55/55, 4.5 s |

What this shows, and what it doesn't:

- `long_file` asks for something near the end of a long file. With 2.2.0 no run could reach it.
- `long_output` hides the failing test at the end of long test output. With 2.2.0 Gemma went looking for it, slowly, and mostly gave up.
- The edit tasks passed before too, and no model wrote a tool call as text in these runs. So the forgiving edits and the text-call check are covered by unit tests here, not by a measured gain.
- Five rounds are few. Differences of one run, such as Qwen's `unknown_tool`, can be chance.
- `truncation` takes longer now, about 8 to 9 seconds instead of 3 to 4: the models read further parts of the large file, where they had to stop before.
