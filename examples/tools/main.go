// Command tools demonstrates a typed function tool that returns the final answer.
//
// Run with: OPENAI_API_KEY=... go run ./examples/tools
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/models/openai"
)

type weatherArgs struct {
	City string `json:"city" jsonschema:"the city to look up weather for"`
}

func main() {
	getWeather := agents.NewTool("get_weather", "Look up the current weather for a city.",
		func(ctx context.Context, tc *agents.ToolContext, args weatherArgs) (agents.ToolResult, error) {
			// A real tool would call a weather API here.
			out := agents.TextResult(fmt.Sprintf("It is sunny and 22°C in %s.", args.City))
			out.Terminate = true
			return out, nil
		})

	agent := &agents.Agent{
		Name:         "weather-bot",
		Instructions: agents.StaticInstructions("Answer weather questions using the get_weather tool."),
		Model:        "gpt-4o",
		Tools:        []*agents.Tool{getWeather},
	}

	// The text cap applies to model history. A terminal tool can return
	// its full report to the caller without another model request.
	res, err := agents.RunSync(context.Background(), agent, "上海今天天气怎么样？", agents.RunOptions{
		Model: agents.ModelOptions{Provider: openai.NewProvider()},
		Exec:  agents.ExecOptions{ToolOutputLimit: 256 << 10},
	})
	if err != nil {
		log.Fatal(err)
	}
	if len(res.TerminalTools) != 1 || res.TerminalTools[0] != getWeather.Name {
		log.Fatal("expected a report produced by get_weather")
	}
	fmt.Println(res.FinalOutputString())
}
