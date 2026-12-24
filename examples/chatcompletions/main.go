// Command chatcompletions streams a tool round trip through DeepSeek.
//
//	DEEPSEEK_API_KEY=... go run ./examples/chatcompletions
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/openai/openai-go/v4/option"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/models/openai"
)

type weatherArgs struct {
	City string `json:"city" jsonschema:"the city to look up weather for"`
}

func main() {
	model := flag.String("model", "deepseek-flash", "DeepSeek model name")
	flag.Parse()
	key := os.Getenv("DEEPSEEK_API_KEY")
	if key == "" {
		log.Fatal("set DEEPSEEK_API_KEY")
	}
	provider := openai.NewChatCompletionsProvider(
		option.WithBaseURL("https://api.deepseek.com"),
		option.WithAPIKey(key),
	).WithProviderID("deepseek-team")
	getWeather := agents.NewTool("get_weather", "Look up the current weather for a city.",
		func(_ context.Context, _ *agents.ToolContext, args weatherArgs) (string, error) {
			return fmt.Sprintf("It is sunny and 22°C in %s.", args.City), nil
		})
	agent := &agents.Agent{
		Name: "weather-bot", Model: *model,
		Instructions: agents.StaticInstructions("Use get_weather for the requested city. Answer in one sentence."),
		Tools:        []*agents.Tool{getWeather},
	}
	stream, _ := agents.Run(context.Background(), agent, "What's the weather in Oslo?", agents.RunOptions{
		Model: agents.ModelOptions{Provider: provider},
	})
	for event, err := range stream {
		if err != nil {
			log.Fatal(err)
		}
		switch e := event.(type) {
		case *agents.RawResponsesStreamEvent:
			if e.Data.Type == agents.EventResponseOutputTextDelta {
				fmt.Print(e.Data.AsResponseOutputTextDelta().Delta)
			}
		case *agents.RunItemStreamEvent:
			if e.Item.Kind == agents.ItemToolCall {
				fmt.Println("Calling", e.Item.FunctionCall().Name)
			}
		}
	}
	fmt.Println()
}
