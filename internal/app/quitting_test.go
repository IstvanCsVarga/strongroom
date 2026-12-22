package app

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Quitting cuts off the secret that is on its way: nobody would hear whether
// it was created, deleted or switched, and what Strongroom has to say about
// the ones before is gone with the window. So whoever quits or closes the
// window meanwhile is asked first, and only a yes quits. Nothing is on its way
// after its end, and nobody is asked then.
func TestQuittingAsksWhileSecretsAreOnTheirWay(t *testing.T) {
	const rest = " is lost.\nStop ends it after that secret, and keeps the list."
	names := []string{"api-key-00", "api-key-01"}
	for name, tt := range map[string]struct {
		run  func(*testing.T, *fixture) error
		want Question
	}{
		"an import": {func(t *testing.T, f *fixture) error {
			_, err := f.ImportSecrets(t.Context(), "payments-prod")
			return err
		}, Question{"Quit while secrets are imported?", "0 of 2 so far. If Strongroom quits now, the secret that is on its way may be created or not, and the list of what was imported" + rest, "Quit"}},
		"a copy": {func(t *testing.T, f *fixture) error {
			_, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", "")
			return err
		}, Question{"Quit while secrets are copied?", "0 of 2 so far. If Strongroom quits now, the secret that is on its way may be created or not, and the list of what was copied" + rest, "Quit"}},
		"a deletion": {func(t *testing.T, f *fixture) error {
			_, err := f.DeleteSecrets(t.Context(), "payments-prod", names)
			return err
		}, Question{"Quit while secrets are deleted?", "0 of 2 so far. If Strongroom quits now, the secret that is on its way may be deleted or not, and the list of what was deleted" + rest, "Quit"}},
		"switching off": {func(t *testing.T, f *fixture) error {
			_, err := f.EnableSecrets(t.Context(), "payments-prod", names, false)
			return err
		}, Question{"Quit while secrets are switched off?", "0 of 2 so far. If Strongroom quits now, the secret that is on its way may be switched off or not, and the list of what was switched off" + rest, "Quit"}},
		"switching on": {func(t *testing.T, f *fixture) error {
			f.azure.Change(func() {
				for _, o := range f.vaults[0].Secrets[:2] {
					o.Versions[1].Disabled = true
				}
			})
			_, err := f.EnableSecrets(t.Context(), "payments-prod", names, true)
			return err
		}, Question{"Quit while secrets are switched on?", "0 of 2 so far. If Strongroom quits now, the secret that is on its way may be switched on or not, and the list of what was switched on" + rest, "Quit"}},
	} {
		for answer, yes := range map[string]bool{"no": false, "yes": true} {
			t.Run(name+", "+answer, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := signedIn(t)
					f.opens(t, "name,value\na,hunter2\nb,hunter2\n")
					f.o.Quit = func() { f.quits++ }
					var asked []Question // about quitting
					f.answer = func(q Question) bool {
						if q.Action != "Quit" {
							return true
						}
						asked = append(asked, q)
						// Whoever tries again meanwhile has one question to answer, not two.
						if MayQuit(f.Service) {
							t.Error("it may quit while the question is open")
						}
						return yes
					}
					writes := 0
					f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
						if !changing(r) {
							return false
						}
						if writes++; writes > 1 {
							return false
						}
						// The first secret is on its way.
						if MayQuit(f.Service) {
							t.Error("it may quit at once while a secret is on its way")
						}
						synctest.Wait() // for the user's answer
						if len(asked) != 1 || asked[0] != tt.want {
							t.Errorf("asked %+v, want %+v", asked, tt.want)
						}
						if !yes && f.quits != 0 {
							t.Error("it has quit after a no")
						}
						// A no is for that try. The next one is asked about like the first.
						if !yes {
							if MayQuit(f.Service) {
								t.Error("it may quit at once after a no")
							}
							synctest.Wait()
							if len(asked) != 2 || asked[1] != tt.want || f.quits != 0 {
								t.Errorf("after a no it asked %+v and has quit %d times, want %+v once more", asked, f.quits, tt.want)
							}
						}
						// After a yes it quits. The system asks once more then, and the user is not.
						if yes && (f.quits != 1 || !MayQuit(f.Service)) {
							t.Errorf("it has quit %d times after a yes", f.quits)
						}
						return false
					}
					if err := tt.run(t, f); err != nil || writes != 2 {
						t.Fatalf("got %v after %d writes", err, writes)
					}
					// It has ended, so there is nothing to lose any more.
					if !MayQuit(f.Service) {
						t.Error("it may not quit after the end")
					}
					synctest.Wait()
					if want := map[bool]int{false: 2, true: 1}[yes]; len(asked) != want {
						t.Errorf("asked %d times: %+v", len(asked), asked)
					}
				})
			})
		}
	}
}

// After the last of several deletions Strongroom waits until Azure has
// finished them. Nothing is on its way by then, so the question to whoever
// quits does not say that a secret may be deleted or not. It says what is
// lost, and that a stop ends the wait, which is true.
func TestQuittingAsksWhileOnlyTheWaitIsLeft(t *testing.T) {
	want := Question{
		"Quit while Strongroom waits for Azure?",
		"Every secret was tried, and none is on its way. Strongroom only waits until Azure has finished deleting them. If it quits now, the list of what was deleted is lost, and the vault can show deleted secrets for a while.\nStop ends the wait, and keeps the list.",
		"Quit",
	}
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		f.azure.Change(func() { f.azure.Settling = time.Hour })
		f.o.Quit = func() { f.quits++ }
		var asked []Question // about quitting
		f.answer = func(q Question) bool {
			if q.Action != "Quit" {
				return true
			}
			asked = append(asked, q)
			f.StopCreating()
			return false
		}
		looks := 0
		f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, "/deletedsecrets/") {
				return false
			}
			if looks++; looks == 1 {
				if MayQuit(f.Service) {
					t.Error("it may quit at once while the list of what was deleted is not told")
				}
				synctest.Wait() // for the user's answer
			}
			return false
		}
		from := time.Now()
		names := []string{"api-key-00", "api-key-01"}
		if got, err := f.DeleteSecrets(t.Context(), "payments-prod", names); err != nil || !reflect.DeepEqual(got, &Changed{Done: names}) {
			t.Errorf("got %+v, %v", got, err)
		}
		if len(asked) != 1 || asked[0] != want || f.quits != 0 {
			t.Errorf("asked %+v and has quit %d times, want %+v", asked, f.quits, want)
		}
		// The stop has ended the wait.
		if took := time.Since(from); looks != 1 || took > 2*time.Second {
			t.Errorf("after the stop it looked %d times and took %v", looks, took)
		}
	})
}

// Without anybody to ask, the answer is no, as to every other question.
func TestQuittingWithNobodyToAsk(t *testing.T) {
	f := signedIn(t)
	f.o.Quit = func() { f.quits++ }
	writes := 0
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPut || r.Header.Get("Authorization") == "" {
			return false
		}
		if writes++; writes == 1 {
			ask := f.o.Confirm
			f.o.Confirm = nil
			if MayQuit(f.Service) || f.quits != 0 {
				t.Errorf("it may quit while a secret is on its way, or has quit %d times", f.quits)
			}
			f.o.Confirm = ask
		}
		return false
	}
	if _, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", ""); err != nil || writes != 2 {
		t.Fatalf("got %v after %d writes", err, writes)
	}
	if len(f.questions) != 1 {
		t.Errorf("asked %+v", f.questions)
	}
}

// Whoever signs out or changes the tenant leaves a copy, an import or a change
// of several secrets behind, which ends before its next secret. The one that
// it has sent is still on its way, and quitting would cut that off like any
// other. Its numbers went with its session, and so did what it was, so the
// question says only what is true.
func TestQuittingAsksAboutWhatAnEarlierSessionHasSent(t *testing.T) {
	want := Question{"Quit while a secret is on its way?", "A copy, an import or a change of several secrets from before you signed out or signed in to something else has one more secret on its way. If Strongroom quits now, nobody knows what has come of that secret.", "Quit"}
	for name, run := range map[string]func(*testing.T, *fixture) error{
		"an import": func(t *testing.T, f *fixture) error {
			_, err := f.ImportSecrets(t.Context(), "payments-prod")
			return err
		},
		"a copy": func(t *testing.T, f *fixture) error {
			_, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", "")
			return err
		},
		"a deletion": func(t *testing.T, f *fixture) error {
			_, err := f.DeleteSecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"})
			return err
		},
		"switching off": func(t *testing.T, f *fixture) error {
			_, err := f.EnableSecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, false)
			return err
		},
	} {
		for how, leave := range map[string]func(*testing.T, *fixture){
			"signed out":        func(t *testing.T, f *fixture) { f.SignOut(t.Context()) },
			"in another tenant": func(t *testing.T, f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) },
		} {
			t.Run(name+", "+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := signedIn(t)
					f.opens(t, "name,value\na,hunter2\nb,hunter2\n")
					f.o.Quit = func() { f.quits++ }
					var asked []Question // about quitting
					f.answer = func(q Question) bool {
						if q.Action == "Quit" {
							asked = append(asked, q)
						}
						return q.Action != "Quit"
					}
					writes := 0
					f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
						if !changing(r) {
							return false
						}
						writes++
						leave(t, f)
						if MayQuit(f.Service) {
							t.Error("it may quit at once while a secret is on its way")
						}
						synctest.Wait() // for the user's answer
						if len(asked) != 1 || asked[0] != want || f.quits != 0 {
							t.Errorf("asked %+v and has quit %d times, want %+v", asked, f.quits, want)
						}
						return false
					}
					if err := run(t, f); err != nil || writes != 1 {
						t.Fatalf("got %v after %d writes", err, writes)
					}
					// That secret has arrived, and nothing else was sent.
					if !MayQuit(f.Service) {
						t.Error("it may not quit after the end")
					}
				})
			})
		}
	}
}

// Nothing is on its way before a copy begins, nor before the yes to it, so the
// window may close then and nobody is asked. The system asks once more before
// it quits. By then the window is gone, and with it everything that a question
// could save: Strongroom is not to stay open without a window. So what was let
// through once is let through again, whatever has begun since.
func TestQuittingThatWasLetThrough(t *testing.T) {
	for name, early := range map[string]bool{"before anything has begun": true, "before the yes to the copy": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := signedIn(t)
				f.o.Quit = func() { f.quits++ }
				closes := func() {
					if !MayQuit(f.Service) {
						t.Error("the window may not close " + name)
					}
				}
				if early {
					closes()
				}
				f.answer = func(q Question) bool {
					if !early && q.Action != "Quit" {
						closes()
					}
					return q.Action != "Quit"
				}
				writes := 0
				f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
					if r.Method != http.MethodPut || r.Header.Get("Authorization") == "" {
						return false
					}
					writes++
					if !MayQuit(f.Service) {
						t.Error("it may not quit after its window was let go")
					}
					synctest.Wait() // for a question, if there is one
					return false
				}
				if _, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", ""); err != nil || writes != 2 {
					t.Fatalf("got %v after %d writes", err, writes)
				}
				// Only the copy has asked, and nobody has quit for the system.
				if len(f.questions) != 1 || f.questions[0].Action == "Quit" || f.quits != 0 {
					t.Errorf("asked %+v, and has quit %d times", f.questions, f.quits)
				}
			})
		})
	}
}

// Restart quits Strongroom to install a new version, and has it start again.
// If that quit comes to nothing, so does the wish to start again: whoever quits
// later wants Strongroom to be gone.
func TestRestartThatDoesNotQuit(t *testing.T) {
	for name, tt := range map[string]struct {
		yes    bool
		before func(*fixture) (after func())
	}{
		"a no":  {false, func(*fixture) func() { return func() {} }},
		"a yes": {true, func(*fixture) func() { return func() {} }},
		"nobody to ask": {false, func(f *fixture) func() {
			ask := f.o.Confirm
			f.o.Confirm = nil
			return func() { f.o.Confirm = ask }
		}},
		"another question is open": {false, func(f *fixture) func() {
			f.asking.Lock()
			return f.asking.Unlock
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &page{latest: "2.1.0"}
				f := withUpdates(t, "", p)
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.o.Quit = func() { // as the system does it
					if MayQuit(f.Service) {
						f.quits++
					}
				}
				f.Update(t.Context())
				if err := f.InstallUpdate(t.Context()); err != nil {
					t.Fatal(err)
				}
				f.answer = func(q Question) bool { return q.Action != "Quit" || tt.yes }
				writes := 0
				f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
					if r.Method != http.MethodPut || r.Header.Get("Authorization") == "" {
						return false
					}
					if writes++; writes > 1 {
						return false
					}
					after := tt.before(f)
					if err := f.Restart(); err != nil {
						t.Error(err)
					}
					synctest.Wait() // for the user's answer
					after()
					if want := map[bool]int{true: 1}[tt.yes]; p.again != tt.yes || f.quits != want {
						t.Errorf("it starts again: %v, and has quit %d times, want %v and %d", p.again, f.quits, tt.yes, want)
					}
					return false
				}
				if _, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", ""); err != nil || writes != 2 {
					t.Fatalf("got %v after %d writes", err, writes)
				}
			})
		})
	}
}
