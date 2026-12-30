package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// errEmptyAnswer is for a model that ended its turn without saying anything.
var errEmptyAnswer = errors.New("the model returned an empty answer; try again")

// getAnswer asks the model and hands the text to show as it arrives, or all of
// it at once without streaming. It returns the whole text. The error can come
// with a text that is worth keeping: a *client.CutOffError means that the
// answer is not complete, and people must be told.
func getAnswer(ctx context.Context, c *client.Client, messages []client.ChatMessage, show func(string)) (string, error) {
	var text strings.Builder
	keep := func(s string) {
		text.WriteString(s)
		show(s)
	}
	var err error
	if cfg.Stream {
		err = c.ChatCompletionStreamContext(ctx, messages, cfg.MaxTokens, cfg.Temperature, keep)
	} else {
		var resp *client.ChatCompletionResponse
		if resp, err = c.ChatCompletionContext(ctx, messages, cfg.MaxTokens, cfg.Temperature); err != nil {
			return "", err
		}
		if len(resp.Choices) > 0 {
			keep(resp.Choices[0].Message.Content)
		}
		err = resp.CutOff(cfg.MaxTokens)
	}
	if err == nil && strings.TrimSpace(text.String()) == "" {
		err = errEmptyAnswer
	}
	return text.String(), err
}

// commandTokens limits the answer that is one shell command. Most of it is for
// models that think before they write.
const commandTokens = 4096

// commandFrom takes the command out of an answer. One that was cut off is no
// command: half of it could do something else.
func commandFrom(resp *client.ChatCompletionResponse) (string, error) {
	if len(resp.Choices) == 0 {
		return "", errors.New("no command generated")
	}
	if err := resp.CutOff(commandTokens); err != nil {
		return "", errors.New("the model did not finish the command; try again or describe a smaller step")
	}
	command := cleanCommand(resp.Choices[0].Message.Content)
	if command == "" {
		return "", errors.New("the model returned no command; try again or say it in other words")
	}
	return command, nil
}
