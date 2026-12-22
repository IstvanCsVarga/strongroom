import { useContext, useEffect, useState } from "react";
import { problem, service, type Problem, type Update } from "./api";
import { AppContext } from "./context";
import { useLoad } from "./hooks";
import * as Icon from "./icons";
import { capital } from "./Trouble";

const hour = 60 * 60 * 1000;

const choices: Record<string, string> = { install: "Install them when I quit", tell: "Tell me", off: "Never look for them" };

/** useUpdate is what Go knows about newer versions. It asks often, and Go decides when that takes a request. */
export function useUpdate(wish?: string) {
  const [hours, setHours] = useState(0);
  useEffect(() => {
    const timer = setInterval(() => setHours((h) => h + 1), hour);
    return () => clearInterval(timer);
  }, []);
  return useLoad(wish ? "update" : "", service.Update, { again: `${wish} ${hours}` });
}

/** News starts over when the setting changes, because Go drops what is ready then. */
function News(news: Update) {
  const app = useContext(AppContext);
  const { version, tried } = news;
  const [busy, setBusy] = useState(false);
  const [installed, setInstalled] = useState("");
  const [trouble, setTrouble] = useState<Problem>();
  const ready = news.ready || installed === version;
  const attempt = (call: PromiseLike<void>) => {
    setTrouble(undefined);
    return call.then(undefined, (e) => setTrouble(problem(e)));
  };
  const install = () => {
    if (busy) return;
    setBusy(true);
    void attempt(
      service.InstallUpdate().then(() => {
        setInstalled(version);
        app.update.reload();
      }),
    ).then(() => setBusy(false));
  };
  return (
    <>
      <p role="status">
        Strongroom {version} is {ready ? "ready. It starts the next time." : tried ? "out. Installing it did not work the last time." : "out."}
      </p>
      {ready ? (
        <button onClick={() => void attempt(service.Restart())}>Restart now</button>
      ) : (
        app.settings.canInstall && (
          <button aria-disabled={busy} onClick={install}>
            {busy ? "Installing…" : "Install"}
          </button>
        )
      )}
      <button onClick={() => void attempt(service.ShowUpdate())}>What is new</button>
      {trouble && <p role="alert">That did not work. {capital(trouble.message)}.</p>}
    </>
  );
}

/** UpdateNotice says at the top that there is a newer version, once for each. */
export function UpdateNotice() {
  const app = useContext(AppContext);
  const [read, setRead] = useState("");
  const news = app.update.value;
  if (!news?.version || news.version === read) return null;
  return (
    <div className="notice news">
      <News key={app.settings.updates} {...news} />
      <button className="quiet" aria-label="Dismiss" title="Dismiss" onClick={() => setRead(news.version)}>
        <Icon.Close />
      </button>
    </div>
  );
}

/** UpdateSettings are two lines of the settings. */
export function UpdateSettings({ save }: { save: (call: PromiseLike<void>) => void }) {
  const app = useContext(AppContext);
  const [looked, setLooked] = useState<Update>();
  const [busy, setBusy] = useState(false);
  const known = looked ?? app.update.value;
  const rule = app.settings.rules.updates; // of the organization, if it has one
  const look = () => {
    if (busy) return;
    setBusy(true);
    service
      .LookForUpdate()
      .then(setLooked, (e) => setLooked({ version: "", ready: false, tried: false, problem: problem(e) }))
      .then(() => {
        setBusy(false);
        app.update.reload();
      });
  };
  if (app.settings.fromStore)
    return (
      <>
        <dt>New versions</dt>
        <dd>The Microsoft Store installs them.</dd>
      </>
    );
  return (
    <>
      <dt>
        <label htmlFor="updates">New versions</label>
      </dt>
      <dd>
        <span className="select">
          <select id="updates" aria-describedby={rule ? "updates-rule" : undefined} value={app.settings.updates} disabled={rule === "off"} onChange={(e) => save(service.SetUpdates(e.target.value))}>
            {Object.keys(choices)
              .filter((choice) => choice !== "install" || app.settings.canInstall)
              .map((choice) => (
                <option key={choice} value={choice}>
                  {choices[choice]}
                </option>
              ))}
          </select>
          <Icon.Chevron />
        </span>
      </dd>
      {rule && (
        <dd id="updates-rule" className="hint">
          {rule === "off" ? "Set by your organization" : "Your organization does not let Strongroom install them."}
        </dd>
      )}
      {rule !== "off" && (
        <dd className="news">
          {known?.problem && <p role="alert">The last try did not work. {capital(known.problem.message)}.</p>}
          {known?.version ? (
            <News key={app.settings.updates} {...known} />
          ) : (
            <>
              {!known?.problem && <p role="status">{looked ? "This is the newest version." : `To find them, Strongroom asks GitHub ${app.settings.updates === "off" ? "when you look" : "when it starts, and once a day"}.`}</p>}
              <button aria-disabled={busy} onClick={look}>
                {busy ? "Looking…" : "Look now"}
              </button>
            </>
          )}
        </dd>
      )}
    </>
  );
}
