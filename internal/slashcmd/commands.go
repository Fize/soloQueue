package slashcmd

import (
	"context"
	"strings"
)

func init() {
	register(&Spec{
		Name: "help", Aliases: []string{"?"}, Usage: "/help",
		Summary: "View available commands",
		run: func(_ context.Context, _ *Dispatcher, req Request, args []string) Result {
			return reply(HelpText(req.Channel))
		},
	})
	register(&Spec{
		Name: "version", Usage: "/version",
		Summary: "View version number",
		run: func(_ context.Context, _ *Dispatcher, req Request, _ []string) Result {
			v := strings.TrimSpace(req.Target.Version)
			if v == "" {
				return reply("SoloQueue")
			}
			return reply("SoloQueue " + v)
		},
	})
	register(&Spec{
		Name: "cancel", Usage: "/cancel [<number>… | <id>… | all]",
		Summary: "List running tasks and delegations, or cancel the ones you name",
		run:     runCancel,
	})
	register(&Spec{
		Name: "clear", Usage: "/clear",
		Summary: "Clear dialogue history",
		run: func(ctx context.Context, _ *Dispatcher, req Request, args []string) Result {
			if len(args) > 0 {
				s, _ := Lookup("clear")
				return usage(s)
			}
			return control(ctx, req.Target.Clear, ControlClear)
		},
	})
	register(&Spec{
		Name: "compact", Usage: "/compact",
		Summary: "Compact context window (no memory save)",
		run: func(ctx context.Context, _ *Dispatcher, req Request, args []string) Result {
			if len(args) > 0 {
				s, _ := Lookup("compact")
				return usage(s)
			}
			return control(ctx, req.Target.Compact, ControlCompact)
		},
	})
	register(&Spec{
		Name: "model", Usage: "/model [show | auto | <provider:model> [effort]] [--yes]",
		Summary: "View or switch this session's model and thinking effort",
		run: func(_ context.Context, _ *Dispatcher, req Request, args []string) Result {
			if req.Target.Model == nil {
				return reply("Model switching is not available for this session.")
			}
			return reply(req.Target.Model(strings.Join(args, " ")))
		},
	})
	register(&Spec{
		Name: "init", Usage: "/init",
		Summary: "Create/update AGENTS.md in the project directory (L2 sessions with a project directory)",
		run: func(_ context.Context, _ *Dispatcher, req Request, args []string) Result {
			if len(args) > 0 {
				s, _ := Lookup("init")
				return usage(s)
			}
			if req.Target.InitPrompt == nil {
				return reply("/init is only available in L2 sessions with a project directory.")
			}
			prompt, err := req.Target.InitPrompt()
			if err != nil {
				return reply(err.Error())
			}
			return Result{Kind: Substitute, Text: prompt}
		},
	})
	register(&Spec{
		Name: "myid", Aliases: []string{"openid"}, Usage: "/myid",
		Summary: "Show your user ID on this channel (for allowlists)",
		run: func(_ context.Context, _ *Dispatcher, req Request, _ []string) Result {
			if req.UserID == "" {
				return reply("No user ID is available on this channel.")
			}
			return reply("Your User ID is:\n" + req.UserID)
		},
	})
}

func control(ctx context.Context, fn func(context.Context) (string, error), op ControlOp) Result {
	if fn == nil {
		return Result{Kind: Control, Control: op}
	}
	text, err := fn(ctx)
	if err != nil {
		return reply("/" + string(op) + " failed: " + err.Error())
	}
	return reply(text)
}

// HelpText renders the commands enabled on ch.
func HelpText(ch Channel) string {
	var b strings.Builder
	b.WriteString("Available commands:")
	for _, s := range Commands(ch) {
		b.WriteString("\n- `/")
		b.WriteString(s.Name)
		b.WriteString("`")
		for _, a := range s.Aliases {
			b.WriteString(" `/" + a + "`")
		}
		b.WriteString(" — ")
		b.WriteString(s.Summary)
	}
	b.WriteString("\n\nA single-line message starting with a command name is handled by the system. Start with `//` (for example `//clear`) to send it to the model as text.")
	return b.String()
}
