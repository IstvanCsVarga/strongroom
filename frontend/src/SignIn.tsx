import { useContext, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { service, until, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { useLoad } from "./hooks";
import * as Icon from "./icons";
import { Field } from "./SecretDialog";
import { typed } from "./Sidebar";
import { Trouble } from "./Trouble";

/** Welcome is what the window shows while nobody is signed in. */
export function Welcome({ notices }: { notices: ReactNode }) {
  const app = useContext(AppContext);
  const [choosing, setChoosing] = useState(false);
  const { appId, rules } = app.settings;
  // The organization's rules name an app that cannot be used, so Go refuses the browser. The page puts first what works.
  const shut = rules.app && !appId;
  return (
    <main className="welcome">
      <div className="notices">{notices}</div>
      <section>
        <Icon.Mark />
        <h1>Strongroom</h1>
        <p>Find, read and copy what your Azure key vaults hold.</p>
        <button
          className={shut ? undefined : "primary"}
          autoFocus={!shut}
          aria-disabled={shut || undefined}
          title={shut ? "Your organization's rules name an app that Strongroom cannot use." : undefined}
          onClick={() => shut || app.signIn()}
        >
          Sign in with your browser
        </button>
        <button className={shut ? "primary" : undefined} autoFocus={shut} onClick={app.takeCLI}>
          {app.askingCLI ? "Asking the Azure CLI…" : "Use the Azure CLI"}
        </button>
        <button className="quiet" onClick={() => setChoosing(true)}>
          Use an app of your company
        </button>
        <small>
          {shut ? (
            // Go refuses the browser then, in these words.
            "Your organization's rules name an app that Strongroom cannot use, so only the session of the Azure CLI works here. For that, run “az login” on this computer first."
          ) : (
            <>The browser opens Microsoft's own sign-in page{appId && <>, for your company's app <span className="whole">{appId}</span></>}. If you have run “az login” on this computer, the Azure CLI's session works as well.</>
          )}{" "}
          Strongroom talks to Azure{rules.updates !== "off" && ", and asks GitHub whether there is a newer version"}.
        </small>
        {/* Whoever cannot sign in for a rule never sees the settings, which say this as well. */}
        {rules.unclear && <small>{rules.unclear}</small>}
      </section>
      {choosing && <CompanyApp close={() => setChoosing(false)} />}
    </main>
  );
}

const guid = "\\s*[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}\\s*";

/** CompanyApp is for people whose company does not let them sign in as the Azure CLI. */
function CompanyApp({ close }: { close: () => void }) {
  const app = useContext(AppContext);
  const [id, setId] = useState(app.settings.appId);
  const [tenant, setTenant] = useState(app.settings.appTenant);
  const [busy, setBusy] = useState(false);
  const [trouble, setTrouble] = useState<Problem | null>(null);
  const asking = useRef<AbortController>(null);
  useEffect(() => () => asking.current?.abort(), []);
  const set = (id: string, tenant: string) => {
    if (busy) return;
    setBusy(true);
    setTrouble(null);
    const { signal } = (asking.current = new AbortController());
    let done = false;
    app
      .save(until(signal, service.SetApp(id, tenant)).then((yes) => void (done = yes)))
      .then(
        () => (done ? service.Stay().then(app.enter).then(close) : undefined), // what went wrong before was with the other app
        (e) => signal.aborted || setTrouble(e),
      )
      .then(() => setBusy(false));
  };
  const save = (e: FormEvent) => {
    e.preventDefault();
    set(id.trim(), tenant.trim());
  };
  const held = app.settings.rules.app; // by the organization, so Go would refuse every change
  const field = { ...typed, required: true, pattern: guid, title: "32 letters and digits with hyphens, as Azure shows them", disabled: held };
  const hint = held ? "Set by your organization" : undefined;
  return (
    <Dialog title="An app of your company" close={close}>
      <p>Strongroom usually signs in as the Azure CLI. If your company does not allow that, it can register an app for Strongroom. Whoever did that has these two IDs for you.</p>
      <form onSubmit={save}>
        <Field label="Application (client) ID" hint={hint}>{(at) => <input {...at} {...field} value={id} onChange={(e) => setId(e.target.value)} />}</Field>
        <Field label="Directory (tenant) ID" hint={hint}>{(at) => <input {...at} {...field} value={tenant} onChange={(e) => setTenant(e.target.value)} />}</Field>
        {trouble && <Trouble problem={trouble} />}
        <div className="buttons">
          {app.settings.appId && !held && (
            <button type="button" onClick={() => set("", "")}>
              Stop using it
            </button>
          )}
          <button type="button" onClick={close}>
            {held ? "Close" : "Cancel"}
          </button>
          {!held && (
            <button className="primary" aria-disabled={busy}>
              Save
            </button>
          )}
        </div>
      </form>
    </Dialog>
  );
}

/** SignIn waits while the user is in the browser. */
export function SignIn({ ask, close }: { ask: string; close: () => void }) {
  const app = useContext(AppContext);
  const { value, problem, busy, reload } = useLoad(`sign in ${ask}`, () => service.SignIn(ask));
  useEffect(() => {
    if (!value) return;
    app.enter(value);
    close();
  }, [value]);
  // Go may have been faster, so it says who is signed in now.
  const cancel = () => {
    close();
    void service.Stay().then(app.enter);
  };
  const failed = !busy && problem;
  return (
    <Dialog title={failed ? "The sign-in did not work" : "Finish signing in in your browser"} close={cancel}>
      {failed ? (
        <Trouble problem={problem} retry={reload} />
      ) : (
        <p>
          Microsoft's sign-in page is open there.{" "}
          {app.settings.appId ? "It shows the name of your company's app." : "It may say “Microsoft Azure CLI”, because Strongroom signs in under that name."} As soon as you are
          done, Strongroom goes on by itself.
        </p>
      )}
      <div className="buttons">
        <button onClick={cancel}>{failed ? "Close" : "Cancel"}</button>
      </div>
    </Dialog>
  );
}
