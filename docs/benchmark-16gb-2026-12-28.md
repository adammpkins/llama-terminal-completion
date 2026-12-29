# Qwen 3.5 9B or Gemma 4 12B on a 16 GB card

Measured 2026-12-28 on one PC: RTX 5070 Ti (16 GB), 32 GB of system RAM, Windows 11, Ollama 0.40.21, 32k context, three
rounds per task. These are the numbers the first run shows next to the choice (plan, section 3).

| | `qwen3.5:9b` | `gemma4:12b` |
|---|---|---|
| Editing files through `lt agent` | 12 of 15 | 14 of 15 |
| Median time per edit task | 15 s | 16 s |
| `lt bench` tool scenarios, clean runs | 1 of 3 | 3 of 3 |
| Coding, thinking off, tuned settings | 7 of 18 (10 s) | 11 of 18 (11 s) |
| Coding, thinking off, Ollama's defaults | 7 of 18 (12 s) | 7 of 18 (8 s) |
| Coding, thinking on, Ollama's defaults | 4 of 18 (125 s) | 11 of 18 (50 s) |
| Reading screenshots | 12 of 12 | 12 of 12 |
| Writing speed | 96 tokens/s | 102 tokens/s |
| Reading speed | 5,500 tokens/s | 3,400 tokens/s |
| Peak system RAM of the model server, edit tasks | 2.8 GB | 12.4 GB |

Tuned: temperature 0.3, presence penalty 0, repeat penalty 1.0. Coding: six one-function tasks judged by hidden tests.

**The rule for the first run:** show both with these numbers. Preselect Gemma, or Qwen when the PC has less than 32 GB of
RAM. Installed RAM is reported slightly under its nominal size (31.7 GB here), so compare against 30 GB.

## How far to trust it

- Small sample. The whole gap in file editing is one task, a function from a written spec (Qwen 0 of 3, Gemma 2 of 3).
- Neither model solved the calculator task in any setting. A reference solution passes that test.
- A third screenshot question was worded ambiguously and is left out for both. With it: Qwen 12 of 15, Gemma 13 of 15.
- Ollama's figure for Gemma's graphics memory (about 1.5 GB) is not credible, so there is no such row.
- Gemma's RAM use comes from the context checkpoints Ollama keeps during a growing conversation.
- Thinking on or off was not compared for file editing, so `lt agent` leaves it at the model's default.
- Qwen 4 35B-A3B at IQ3_XXS loads on this card, but left the PC with 0.6 GB of free RAM. Not measured further yet.
