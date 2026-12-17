package session

import (
	"context"
	"errors"

	"github.com/xiaobaitu/soloqueue/internal/slashcmd"
)

const userCancelReason = "user requested cancellation"

func (b *channelAdapterBase) channelOwnerOf(runID string) string {
	b.runMu.Lock()
	defer b.runMu.Unlock()
	return b.channelOwners[runID]
}

// slashTarget binds the slash command capabilities of a channel session to
// the caller identified by ctx (channel, account, conversation, user).
func (b *channelAdapterBase) slashTarget(ctx context.Context, get func(context.Context) (*Session, error)) slashcmd.Target {
	owner := ChannelRequestOwner(ctx)
	return slashcmd.Target{
		Clear: func(ctx context.Context) (string, error) {
			sess, err := get(ctx)
			if err != nil {
				return "", err
			}
			if err := sess.Clear(); err != nil {
				return "", err
			}
			return "Conversation history cleared.", nil
		},
		Compact: func(ctx context.Context) (string, error) {
			sess, err := get(ctx)
			if err != nil {
				return "", err
			}
			if err := b.compactAndReap(ctx, sess); err != nil {
				return "", err
			}
			return "Context window compacted (history summarized, no memory save).", nil
		},
		Model: func(arg string) string {
			sess, err := get(ctx)
			if err != nil {
				return "Session unavailable: " + err.Error()
			}
			return sess.ModelCommand(arg)
		},
		InitPrompt: func() (string, error) {
			sess, err := get(ctx)
			if err != nil {
				return "", err
			}
			return sess.InitPrompt()
		},
		Work: func() slashcmd.Work {
			sess, err := get(ctx)
			if err != nil {
				return slashcmd.Work{}
			}
			return sess.Work(func(runID, runOwner string) bool {
				return runOwner == owner || b.channelOwnerOf(runID) == owner
			})
		},
		Cancel: func(ctx context.Context, item slashcmd.WorkItem) error {
			sess, err := get(ctx)
			if err != nil {
				return err
			}
			if item.Kind == slashcmd.WorkRun {
				err := sess.CancelRunOwned(item.ID, owner, userCancelReason)
				if errors.Is(err, ErrNoActiveTask) {
					return errors.New("already finished")
				}
				return err
			}
			return sess.CancelDispatch(item.ID, userCancelReason)
		},
	}
}

// SlashTarget implements the channel bridges' optional slash command hook.
func (a *SessionAskAdapter) SlashTarget(ctx context.Context) slashcmd.Target {
	return a.slashTarget(ctx, func(context.Context) (*Session, error) {
		if sess := a.mgr.Session(); sess != nil {
			return sess, nil
		}
		return nil, errors.New("no active session")
	})
}

// SlashTarget implements the channel bridges' optional slash command hook.
func (a *L2ChannelAdapter) SlashTarget(ctx context.Context) slashcmd.Target {
	return a.slashTarget(ctx, a.getSession)
}
