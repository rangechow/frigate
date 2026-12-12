package dsh

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestProtocol(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node required")
	}
	t.Setenv("FRIGATE_PASSWORD", "must-not-reach-launcher")
	prelude := `const send=(type,fields={})=>console.log(JSON.stringify({v:2,type,run_id:"r",execution_instance:"i",seq:1,...fields}));`
	for _, tc := range []struct {
		name, script string
		want         error
	}{
		{"unsupported", `send('ready',{v:1})`, ErrBeforeSubmit},
		{"exit", `send('ready');process.stdin.once("data",()=>process.exit(0))`, ErrLost},
		{"wrong-instance", `send('ready');process.stdin.once("data",()=>send("completed",{execution_instance:"old"}))`, ErrLost},
		{"truncated", `send('ready');process.stdin.once("data",()=>console.log("broken"))`, ErrLost},
		{"unknown", `send('ready');process.stdin.once("data",()=>send("observation",{state:"unknown"}))`, ErrLost},
		{"changed-replay", `send("ready");process.stdin.once("data",()=>{send("action",{action:{id:1}});send("action",{action:{id:2}});send("completed",{seq:2})})`, ErrLost},
		{"confirmed", `send("ready");process.stdin.once("data",()=>{send("text",{text:process.env.FRIGATE_MODEL_API_KEY});send("completed",{seq:2});send("failed",{seq:3})})`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			process := Process{Command: node, Args: []string{"-e", prelude + `if(process.env.FRIGATE_PASSWORD)process.exit(1);` + tc.script}}
			got := []string{}
			err := process.Run(ctx, Request{RunID: "r", Instance: "i", Plan: map[string]string{"job": "test"}, Env: map[string]string{"FRIGATE_MODEL_API_KEY": "fixture-only"}}, func(f Frame, _ Send) error {
				got = append(got, f.Type)
				if strings.Contains(f.Text, "fixture-only") {
					t.Fatal("leaked credential")
				}
				return nil
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			if tc.want == nil && strings.Join(got, ",") != "text,completed" {
				t.Fatal(got)
			}
		})
	}
}
