package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/perm"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/tui"
	"github.com/NanQiaoMi/auto-harness/version"
)

// runTUIREPL runs the interactive loop on the differential-rendering
// screen: model output updates a single pending line, so only the changed
// row is rewritten instead of scrolling the whole screen.
func runTUIREPL(ctx context.Context, rt *harnessruntime.Runtime, gitOut *commandOutput, quiet bool, initialImages []llm.Image) {
	theme := tui.DefaultTheme()

	term := tui.NewProcessTerminal()
	screen := tui.NewScreen(term, theme)

	transcript := tui.NewTranscript()
	editor := tui.NewEditor("> ")
	editor.Style = theme.User

	root := &tui.Container{}
	root.Add(transcript)
	root.Add(editor)
	screen.SetRoot(root)

	// The screen owns the terminal input. The collector reassembles the
	// raw bytes into lines, which the REPL and the permission prompt
	// share.
	lines := tui.NewLineInput()
	screen.SetOnInput(func(data string) { lines.Feed(data) })
	lines.SetOnPartial(func(text string) {
		editor.Value = text
		screen.RequestRender()
	})
	rt.SetLineReader(lines)

	// The permission prompt asks a question while the screen renders.
	// Writing it to the transcript keeps the two from interleaving.
	promptOut := tui.NewTranscriptWriter(transcript, screen.RequestRender)
	rt.SetPermissionOutput(promptOut)
	if gitOut != nil {
		gitOut.Set(promptOut)
	}

	transcript.Appendf("auto-harness %s — model %s (%s). /help for commands.", version.Version, rt.Config.Model, rt.Config.Provider)
	transcript.Append("")

	// The "!" shortcut writes into the transcript: the screen owns the
	// terminal, so stdout would interleave with the frame updates.
	if rt.Shell != nil {
		rt.Shell.Out = promptOut
	}

	// The prompt templates and skills are slash commands like any other,
	// and they write into the transcript too: the screen owns the
	// terminal, so stdout would interleave with the frame updates.
	rt.SetCommandOutput(func(line string) {
		transcript.Append(line)
		screen.RequestRender()
	})

	// The model streams into the transcript's pending line; the screen
	// diffs it against the previous frame.
	// streaming is shared by every event handler, and tool calls can
	// run in parallel, so the flag is guarded.
	var streamingMu sync.Mutex
	streaming := false
	setStreaming := func(on bool) {
		streamingMu.Lock()
		streaming = on
		streamingMu.Unlock()
	}
	rt.Bus.On(ext.EventMessageUpdate, func(e *ext.Event) error {
		if ext.AgentID(e) != "" {
			return nil
		}
		if e.Data != nil {
			if t, _ := e.Data["thinking"].(bool); t {
				return nil
			}
		}
		streamingMu.Lock()
		if !streaming {
			streaming = true
			transcript.SetPending("")
		}
		streamingMu.Unlock()
		transcript.SetPending(transcript.Pending() + e.Text)
		screen.RequestRender()
		return nil
	})
	// Each model message is committed as its own line, so two turns do
	// not run together.
	rt.Bus.On(ext.EventMessageEnd, func(e *ext.Event) error {
		if ext.AgentID(e) != "" {
			return nil
		}
		if pending := transcript.Pending(); pending != "" {
			transcript.Append(pending)
			transcript.SetPending("")
		}
		setStreaming(false)
		screen.RequestRender()
		return nil
	})
	// The tool notices go through the renderers, so an extension that
	// registers one takes over the presentation of its tool.
	notice := &toolNotice{registry: rt.Tools, cwd: rt.Workdir}
	notice.install(rt.Bus, quiet, func() bool { return false }, func(line string) {
		transcript.Append(line)
		screen.RequestRender()
	})
	installGuardNotice(rt.Bus, func(line string) {
		transcript.Append(line)
		screen.RequestRender()
	})

	if err := screen.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "harness: tui start: %v\n", err)
		return
	}
	defer screen.Stop()

	done := make(chan struct{})
	defer close(done)
	go screen.Run(33*time.Millisecond, done)

	scanner := perm.NewScanner(lines)

	// The run happens in the background so the screen keeps reading
	// input: a line typed while the model works joins the queue the run
	// drains between turns.
	//
	// The channel is the flag: nil means no run is in progress, and only
	// the REPL goroutine assigns it.
	var runDone chan struct{}

	startRun := func(prompt string, images []llm.Image) {
		ch := make(chan struct{})
		runDone = ch
		go func() {
			defer close(ch)
			res, err := rt.Agent.RunWithImages(ctx, prompt, images)
			if err != nil {
				transcript.Appendf("error: %v", err)
				screen.RequestRender()
				return
			}
			// The streamed text is committed when the message ends; the
			// final answer may not have been streamed at all.
			if res.Final != "" {
				history := transcript.Lines()
				last := ""
				if len(history) > 0 {
					last = history[len(history)-1]
				}
				if res.Final != last {
					transcript.Append(res.Final)
				}
			}
			screen.RequestRender()
			// A line typed in the last instant of the run was queued
			// after the agent's last drain; run it here.
			if err := rt.Agent.Drain(ctx); err != nil {
				transcript.Appendf("error: %v", err)
				screen.RequestRender()
			}
		}()
	}

	wait := func() {
		if runDone != nil {
			<-runDone
			runDone = nil
		}
	}

	for {
		if !scanner.Scan() {
			// A run in progress still gets to finish.
			wait()
			return
		}
		line := strings.TrimSpace(scanner.Text())
		editor.Value = ""
		screen.RequestRender()
		if line == "" {
			continue
		}

		// While a run is in progress, a plain line is a follow-up: it
		// joins the queue. Slash commands and "!" still work, because
		// they never touch the model.
		if runDone != nil && !strings.HasPrefix(line, "/") && !strings.HasPrefix(line, "!") {
			clean, imgs, err := extractPromptImages(line, rt.Workdir)
			if err != nil {
				transcript.Appendf("error: %v", err)
				screen.RequestRender()
				continue
			}
			if err := rt.Agent.EnqueueWithImages(clean, imgs); err != nil {
				transcript.Appendf("error: %v", err)
			} else {
				transcript.Appendf("> %s (queued)", line)
			}
			screen.RequestRender()
			continue
		}

		if strings.HasPrefix(line, "/") {
			if err := handleCommand(ctx, rt.Commands, line, promptOut, promptOut); errors.Is(err, harnessruntime.ErrExitREPL) {
				return
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			return
		}
		// The "!" shortcut runs a shell command without asking the
		// model.
		if rt.Shell != nil {
			if handled, err := rt.Shell.Handle(ctx, line); handled {
				if err != nil {
					transcript.Appendf("error: %v", err)
					screen.RequestRender()
				}
				continue
			}
		}
		clean, imgs, err := extractPromptImages(line, rt.Workdir)
		if err != nil {
			transcript.Appendf("error: %v", err)
			screen.RequestRender()
			continue
		}
		if len(initialImages) > 0 {
			imgs = append(initialImages, imgs...)
			initialImages = nil
		}
		transcript.Appendf("> %s", line)
		screen.RequestRender()

		// Two runs must never interleave on one history.
		wait()
		startRun(clean, imgs)
	}
}
