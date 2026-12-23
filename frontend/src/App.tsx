import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { problem, service, until, type Problem, type Settings, type State } from "./api";
import { ClipboardBar, useClipboard } from "./ClipboardBar";
import { AppContext, type App as AppState } from "./context";
import { useLoad, useNearbyFocus, useOnePress } from "./hooks";
import { SignIn, Welcome } from "./SignIn";
import { Notice, Trouble, type Closed } from "./Trouble";
import { UpdateNotice, useUpdate } from "./Updates";
import { Workspace } from "./Workspace";

/**
 * useTheme follows the system unless the user has chosen. It does nothing until
 * that is known: the window already has the right colour.
 */
function useTheme(setting?: string) {
  useLayoutEffect(() => {
    if (!setting) return;
    const dark = matchMedia("(prefers-color-scheme: dark)");
    const apply = () => (document.documentElement.dataset.theme = setting === "system" ? (dark.matches ? "dark" : "light") : setting);
    apply();
    dark.addEventListener("change", apply);
    return () => dark.removeEventListener("change", apply);
  }, [setting]);
}

/**
 * Dropped files and links would otherwise open in place of the app. What is
 * dragged away, such as a selection with a secret in it, would end up elsewhere.
 * And macOS looks up what is pressed firmly, also on the web.
 */
function useNoGestures() {
  useEffect(() => {
    const refuse = (e: Event) => e.preventDefault();
    const events = ["dragstart", "dragover", "drop", "webkitmouseforcewillbegin"];
    events.forEach((e) => window.addEventListener(e, refuse));
    return () => events.forEach((e) => window.removeEventListener(e, refuse));
  }, []);
}

export default function App() {
  const [settings, setSettings] = useState<Settings>();
  const [session, setSession] = useState<State>();
  const [asking, setAsking] = useState<string | null>(null); // what the browser is open for
  const [askingCLI, setAskingCLI] = useState(false);
  const [trouble, setTrouble] = useState<{ problem: Problem; retry?: () => void } | null>(null);
  const [starts, setStarts] = useState(0);
  const [read, setRead] = useState(false); // the notice
  const { copy, copyAddress, copyName, copyPassword, holdsPassword, ...clipboard } = useClipboard();
  const [has, setHas] = useState<{ vault: string; closed: Closed }>(); // what a vault has for the copy that it has refused for lack of a role
  const newest = useRef(-1);
  const gone = useRef({ at: 0 }); // when a dialog went away last
  useTheme(settings?.theme);
  useNoGestures();
  useNearbyFocus();
  useOnePress();

  const fail = useCallback((e: unknown) => {
    const shown = { problem: problem(e) };
    setTrouble(shown);
    return () => setTrouble((now) => (now === shown ? null : now));
  }, []);
  const enter = useCallback((s: State, retry?: () => void) => {
    if (s.connection < newest.current) return; // it took longer than a later one
    if (s.connection > newest.current) {
      newest.current = s.connection;
      setSession(s);
      setTrouble(null); // Go has forgotten how to solve the old ones
      clipboard.forget();
    }
    if (s.problem) setTrouble({ problem: s.problem, retry });
  }, []);
  const startAgain = () => {
    newest.current = -1;
    setSession(undefined);
    setTrouble(null);
    setStarts((n) => n + 1);
  };

  useEffect(() => {
    const stop = new AbortController();
    const unless = <T,>(then: (v: T) => void) => (v: T) => stop.signal.aborted || then(v);
    until(stop.signal, service.Settings()).then(unless(setSettings), unless(fail));
    until(stop.signal, service.Start()).then(unless((s) => enter(s, startAgain)), unless(fail));
    return () => stop.abort();
  }, [starts]);

  const tenants = useLoad(session?.signedIn ? session.account : "", service.Tenants, { again: `${session?.connection}` });

  // Go asks nobody where the organization has switched updates off, so there is nothing to ask Go for.
  const update = useUpdate(settings?.fromStore || settings?.rules.updates === "off" ? "" : settings?.updates);

  if (!settings || !session) return trouble ? <Trouble problem={trouble.problem} /> : <Starting />;

  const app: AppState = {
    settings,
    session,
    tenants,
    update,
    signIn: (ask = "") => setAsking(ask),
    takeCLI: () => {
      if (askingCLI) return;
      setAskingCLI(true);
      void service.UseCLI().then(enter, fail).then(() => setAskingCLI(false));
    },
    askingCLI,
    enter,
    copy,
    // The bar with the clipboard is no part of a vault, and only a vault knows which roles there are for its values.
    uncopied: clipboard.copied.last?.refused,
    explain: (vault, closed) => setHas(closed && { vault, closed }),
    forget: clipboard.forget,
    copyAddress,
    copyName,
    copyPassword,
    holdsPassword,
    fail,
    save: (call) =>
      call.then(
        () => service.Settings().then(setSettings, (e) => void fail(e)),
        (e) => {
          throw problem(e);
        },
      ),
    gone: gone.current,
  };
  const notices = (
    <>
      <UpdateNotice />
      {settings.notice && !read && <Notice text={settings.notice} close={() => setRead(true)} />}
      {trouble && <Notice {...trouble} close={() => setTrouble(null)} />}
    </>
  );

  return (
    <AppContext.Provider value={app}>
      {session.signedIn ? <Workspace key={`${session.tenant} ${session.account}`} notices={notices} /> : <Welcome notices={notices} />}
      <ClipboardBar {...clipboard} has={has} />
      {asking !== null && <SignIn ask={asking} close={() => setAsking(null)} />}
    </AppContext.Provider>
  );
}

const Starting = () => (
  <main className="starting" aria-busy="true">
    Connecting to Azure
  </main>
);
