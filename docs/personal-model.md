# A personal model from your own conversations

For one person with one graphics card who wants a model that knows their
projects. The honest warning first: a small set (under a few hundred
examples) rarely helps, and can make the model worse. Export what you have
and look at the number before you spend a day on this.

## 1. Export

```console
lt export lora
```

Collects every saved session (`lt ask --session <name>`, `lt agent --session
<name>`) and every chat conversation into `lt-dataset.jsonl` in the current
folder, one example per user turn that ended well. Your words are in that
file, so it is written with mode 0600 and never overwritten without
`--force`. `--dry-run` only counts, `--session <name>` limits the export,
and `-o -` writes to stdout instead of a file.

## 2. Look through the file

Read a dozen lines. You are about to teach a model to imitate everything in
there: your questions, the answers you kept, the commands you ran. Delete
the lines you would not want repeated. Common secrets are already replaced
with `[redacted]`, not every one, so skim for the rest.

## 3. Split off a test set

Shuffle the lines and move 10% of them into a separate file. That file stays
out of the training set entirely; it is what you judge the result with.

## 4. Train a LoRA

Use a tool of your choice; Unsloth, Axolotl and llama-factory are common
examples. Point it at the training file, which is already in the OpenAI chat
format, on top of the base model you already run. Keep the adapter small:
you are teaching style and facts about your setup, not new abilities.

## 5. Make a GGUF

Convert the trained adapter (and the base model, if you do not have its
GGUF yet) with the converter your training tool points you to, at a
quantization that fits your card with room left for context.

## 6. Load it in Ollama

Put a Modelfile next to the files:

```dockerfile
FROM <base-model>
ADAPTER ./adapter.gguf
```

and register the result:

```console
ollama create my-lt -f Modelfile
```

## 7. Compare before you switch

Declare both under `models:` in the config, measure them, and give both the
same tasks from your own work, some of them from the test set:

```console
lt models probe
lt swarm --no-judge "a question you know the answer to"
```

Switch the default only if the new model wins.

## 8. Go back if it is not better

If it is not clearly better, keep the old model: delete the new one
(`ollama rm my-lt`) and stop. Nothing else changes; exporting, training and
loading touched none of your sessions or history.
