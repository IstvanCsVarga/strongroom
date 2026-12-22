import { useContext, useState } from "react";
import { Method, service, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import * as Icon from "./icons";
import { Trouble } from "./Trouble";
import { UpdateSettings } from "./Updates";

const times = [10, 20, 30, 60, 120, 300, 0];

const inWords = (seconds: number) => {
  if (!seconds) return "Never";
  if (seconds % 60) return seconds === 1 ? "1 second" : `${seconds} seconds`;
  return seconds === 60 ? "1 minute" : `${seconds / 60} minutes`;
};

export function SettingsDialog({ close }: { close: () => void }) {
  const app = useContext(AppContext);
  const { theme, clipboardSeconds, version, appId, rules } = app.settings;
  const most = rules.clipboardSeconds; // that the organization allows, if it has a say
  const [problem, setProblem] = useState<Problem | null>(null);
  const save = (call: PromiseLike<void>) => void app.save(call).then(() => setProblem(null), setProblem);
  return (
    <Dialog title="Settings" close={close}>
      {problem && <Trouble problem={problem} />}
      <dl className="settings">
        <dt id="theme">Appearance</dt>
        <dd>
          <div role="radiogroup" aria-labelledby="theme" className="segments">
            {["system", "light", "dark"].map((t) => (
              <label key={t}>
                <input type="radio" name="theme" checked={theme === t} onChange={() => save(service.SetTheme(t))} />
                <span>{t === "system" ? "As the system" : t === "light" ? "Light" : "Dark"}</span>
              </label>
            ))}
          </div>
        </dd>
        <dt>
          <label htmlFor="clear">Clear a copied secret after</label>
        </dt>
        <dd>
          <span className="select">
            <select id="clear" aria-describedby={most > 0 ? "clear-rule" : undefined} value={clipboardSeconds} onChange={(e) => save(service.SetClipboardSeconds(Number(e.target.value)))}>
              {[...times, ...(times.includes(clipboardSeconds) ? [] : [clipboardSeconds])]
                .filter((s) => !most || (s > 0 && s <= most))
                .map((s) => (
                  <option key={s} value={s}>
                    {inWords(s)}
                  </option>
                ))}
            </select>
            <Icon.Chevron />
          </span>
        </dd>
        {/* What the organization has set is said under the setting, in a line of its own. */}
        {most > 0 && (
          <dd id="clear-rule" className="hint">
            Your organization allows at most {inWords(most)}.
          </dd>
        )}
        <UpdateSettings save={save} />
        {rules.noFiles && (
          <>
            <dt>Files with secrets</dt>
            <dd>Not allowed</dd>
            <dd className="hint">Set by your organization</dd>
          </>
        )}
        {rules.app && (
          <>
            <dt>App to sign in as</dt>
            {appId ? (
              <dd className="whole">
                <bdi>{appId}</bdi>
              </dd>
            ) : (
              <dd>None that Strongroom can use</dd>
            )}
            <dd className="hint">Set by your organization</dd>
          </>
        )}
        <dt>Signed in as</dt>
        <dd>
          <div>
            <bdi>{app.session.account}</bdi> <small>through {app.session.method === Method.MethodCLI ? "the Azure CLI" : "your browser"}</small>
          </div>
          <button onClick={() => void service.SignOut().then(app.enter, app.fail)}>Sign out</button>
        </dd>
      </dl>
      {rules.unclear && <p className="hint">{rules.unclear}</p>}
      <div className="buttons">
        <small>Strongroom {version}</small>
        <button className="primary" onClick={close}>
          Done
        </button>
      </div>
    </Dialog>
  );
}
