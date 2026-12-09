package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/taba"
)

type promptRenderRequest struct {
	ID     string            `json:"id"`
	Inputs map[string]string `json:"inputs"`
}

type promptRenderResult struct {
	Text       string             `json:"text"`
	Provenance prompts.Provenance `json:"provenance"`
}

func promptsRenderCommand(asJSON *bool, localContext func(*cobra.Command) (prompts.Context, error)) *cobra.Command {
	var inputs []string
	var requestsFile string
	cmd := &cobra.Command{
		Use:   "render [id]",
		Short: "Render agent prompts with supplied inputs",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			requests, err := readPromptRenderRequests(cmd.InOrStdin(), args, requestsFile, inputs)
			if err != nil {
				return err
			}
			ctx, err := localContext(cmd)
			if err != nil {
				return err
			}
			results := make([]promptRenderResult, 0, len(requests))
			for _, request := range requests {
				rendered, err := prompts.Render(ctx, request.ID, request.Inputs)
				if err != nil {
					return err
				}
				results = append(results, promptRenderResult{Text: rendered.String(), Provenance: rendered.Provenance()})
			}
			if *asJSON {
				var data any = results
				if requestsFile == "" {
					data = results[0]
				}
				return emit(envelope{OK: true, Data: data}, true)
			}
			for _, result := range results {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), result.Text); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&inputs, "input", nil, "Supply a template input as key=value (repeatable)")
	cmd.Flags().StringVar(&requestsFile, "requests", "", "Read a JSON array of requests from stdin (-)")
	return cmd
}

func readPromptRenderRequests(stdin io.Reader, args []string, requestsFile string, inputs []string) ([]promptRenderRequest, error) {
	if requestsFile != "" {
		if requestsFile != "-" || len(args) != 0 || len(inputs) != 0 {
			return nil, errors.New("--requests - replaces the prompt ID and --input flags")
		}
		decoder := json.NewDecoder(stdin)
		decoder.DisallowUnknownFields()
		var requests []promptRenderRequest
		if err := decoder.Decode(&requests); err != nil {
			return nil, fmt.Errorf("decode prompt requests: %w", err)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, errors.New("expected a single JSON array of prompt requests")
		}
		if requests == nil {
			return nil, errors.New("expected a JSON array of prompt requests")
		}
		return requests, nil
	}
	if len(args) != 1 {
		return nil, errors.New("a prompt ID or --requests - is required")
	}
	values := make(map[string]string, len(inputs))
	for _, input := range inputs {
		key, value, ok := strings.Cut(input, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("expected key=value for --input, got %q", input)
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("duplicate prompt input %q", key)
		}
		values[key] = value
	}
	return []promptRenderRequest{{ID: args[0], Inputs: values}}, nil
}

func gatewayPromptContext(collection string, harness *openclaw.Harness) prompts.Context {
	state := gatewayStateDir()
	if harness == nil && collection != "" {
		name := collection
		if task := openclaw.TaskOf(collection); task != "" {
			name = task
		}
		if folder := openclaw.CollectionFolder(state, name); folder != "" {
			if c, err := taba.OpenCollection(folder); err == nil {
				binding := c.Config.OpenClaw
				if binding.Harness != openclaw.NoHarness && binding.HarnessRemote != "" {
					harness = &openclaw.Harness{Name: binding.Harness, Remote: binding.HarnessRemote, Ref: binding.HarnessRef}
				}
			}
		}
	}
	return openclaw.Prompts(state, collection, harness)
}
