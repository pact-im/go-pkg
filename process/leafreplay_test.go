package process_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

type itfLeafState struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		HasStop itfOption[bool]   `json:"hasStop"`
		Err     itfOption[itfTag] `json:"err"`
	} `json:"mbt::nondetPicks"`
	State struct {
		HasStop    bool   `json:"hasStop"`
		BgCanceled bool   `json:"bgCanceled"`
		Fg         itfTag `json:"fg"`
		Main       itfTag `json:"main"`
		ResultErr  itfTag `json:"resultErr"`
	} `json:"s"`
}

func TestQuintLeafReplay(t *testing.T) {
	errCB := errors.New("replay cb err")
	errStop := errors.New("replay stop err")
	errRun := errors.New("replay run err")

	errForTag := func(t *testing.T, tag string) error {
		t.Helper()
		switch tag {
		case "ErrNone":
			return nil
		case "ErrCB":
			return errCB
		case "ErrStop":
			return errStop
		case "ErrRun":
			return errRun
		default:
			t.Fatalf("unknown Leaf ErrKind tag %q", tag)
			return nil
		}
	}

	traces := loadITFTraces[itfLeafState](t, "leaf*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(s itfLeafState) string { return s.Action }, []string{
			"fgFinish", "mainFinishCB", "mainFinishStop", "parentCancel", "mainJoin",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parentCtx, parentCancel := context.WithCancel(t.Context())
				defer parentCancel()

				fgRelease := make(chan error, 1)
				cbRelease := make(chan error, 1)
				stopRelease := make(chan error, 1)
				stopEntered := make(chan struct{})
				bgCtxCh := make(chan context.Context, 1)
				runDone := make(chan error, 1)

				var bgCtx context.Context
				var joined bool

				defer func() {
					select {
					case cbRelease <- nil:
					default:
					}
					select {
					case stopRelease <- nil:
					default:
					}
					select {
					case fgRelease <- nil:
					default:
					}
					parentCancel()
					if !joined && bgCtx != nil {
						err := <-runDone
						_ = err
					}
					synctest.Wait()
				}()

				for i, st := range tr.states {
					switch st.Action {
					case "init":
						var stopFn func(context.Context) error
						if st.State.HasStop {
							stopFn = func(_ context.Context) error {
								close(stopEntered)
								return <-stopRelease
							}
						}
						leaf := process.Leaf(
							func(_ context.Context) error {
								return <-fgRelease
							},
							stopFn,
						)
						go func() {
							runDone <- leaf.Run(parentCtx, func(ctx context.Context) error {
								bgCtxCh <- ctx
								return <-cbRelease
							})
						}()
						bgCtx = <-bgCtxCh
						synctest.Wait()
					case "fgFinish":
						fgRelease <- errForTag(t, st.Picks.Err.must(t).Tag)
						synctest.Wait()
					case "mainFinishCB":
						cbRelease <- errForTag(t, st.Picks.Err.must(t).Tag)
						synctest.Wait()
					case "mainFinishStop":
						stopRelease <- errForTag(t, st.Picks.Err.must(t).Tag)
						synctest.Wait()
					case "parentCancel":
						parentCancel()
						synctest.Wait()
					case "mainJoin":
						gotErr := <-runDone
						joined = true
						wantErr := errForTag(t, st.State.ResultErr.Tag)
						if !errors.Is(gotErr, wantErr) || (gotErr == nil) != (wantErr == nil) {
							t.Fatalf("step %d (mainJoin): Leaf.Run() = %v, want %v", i, gotErr, wantErr)
						}
					default:
						t.Fatalf("step %d: unknown leaf action %q", i, st.Action)
					}

					if got := bgCtx.Err() != nil; got != st.State.BgCanceled {
						t.Fatalf("step %d (%s): bgCtx canceled = %v, want %v", i, st.Action, got, st.State.BgCanceled)
					}
					if st.State.Main.Tag == "MInStop" {
						select {
						case <-stopEntered:
						default:
							t.Fatalf("step %d (%s): gracefulStop not entered in MInStop", i, st.Action)
						}
					}
					if st.State.Main.Tag != "MDone" && (st.State.Main.Tag != "MJoining" || st.State.Fg.Tag != "FgDone") {
						if len(runDone) > 0 {
							t.Fatalf("step %d (%s): Leaf.Run returned early in stage %s (fg=%s)", i, st.Action, st.State.Main.Tag, st.State.Fg.Tag)
						}
					}
				}
			})
		})
	}
}
