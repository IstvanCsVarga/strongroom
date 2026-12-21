import { useContext, useEffect, useRef, useState } from "react";
import { problem, Reason, service, until, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { away, date } from "./format";
import { useLoad } from "./hooks";
import { Trouble } from "./Trouble";

type Props = {
  vault: string;
  /** back gets the name of a secret that is back, or nothing if one may be. */
  back: (name?: string) => void;
  close: () => void;
};

/** DeletedDialog lists the deleted secrets that Azure still keeps, brings them back and purges them. */
export function DeletedDialog({ vault, back, close }: Props) {
  const { session } = useContext(AppContext);
  const deleted = useLoad("deleted", () => service.DeletedSecrets(vault), { again: `${session.connection}` });
  const [coming, setComing] = useState(""); // the one that is on its way
  const [going, setGoing] = useState(""); // the one that is being purged
  const [purged, setPurged] = useState<string[]>([]);
  const [trouble, setTrouble] = useState<{ problem: Problem; change: "recover" | "purge" } | null>(null);
  const busy = !!coming || !!going;
  const left = deleted.value?.filter((d) => !purged.includes(d.name));
  const asking = useRef<AbortController>(null);
  useEffect(() => () => asking.current?.abort(), []);

  const bring = (name: string) => {
    if (busy) return;
    setComing(name);
    setTrouble(null);
    const stop = (asking.current = new AbortController());
    until(stop.signal, service.RecoverSecret(vault, name)).then(
      (yes) => {
        setComing("");
        if (!yes) return;
        back(name);
        close();
      },
      (e) => {
        if (stop.signal.aborted) return;
        setComing("");
        setTrouble({ problem: problem(e), change: "recover" });
      },
    );
  };
  // Go asks the user before it purges anything.
  const purge = (name: string) => {
    if (busy) return;
    setGoing(name);
    setTrouble(null);
    const stop = (asking.current = new AbortController());
    until(stop.signal, service.PurgeSecret(vault, name)).then(
      (yes) => {
        setGoing("");
        if (yes) setPurged((old) => [...old, name]);
      },
      (e) => {
        if (stop.signal.aborted) return;
        setGoing("");
        const p = problem(e);
        setTrouble({ problem: p, change: "purge" });
        // It may be purged all the same, or it is not what the list shows any more.
        if (p.reason === Reason.Unsure || p.reason === Reason.NotFound) deleted.reload();
      },
    );
  };
  const cancel = () => {
    if (coming || trouble?.change === "recover") back(); // it may be too late, or the last try may have got through
    close();
  };
  return (
    <Dialog title={`Deleted secrets in ${vault}`} close={cancel}>
      <p>Azure keeps them for a while. Until they are gone for good, nothing else can have their names.</p>
      {left?.some((d) => d.protected) && <p className="hint">{vault} has purge protection, so nobody can purge what is deleted here. Azure removes it for good on its day.</p>}
      {trouble && <Trouble problem={trouble.problem} vault={vault} change={trouble.change} />}
      {deleted.problem && <Trouble problem={deleted.problem} vault={vault} retry={deleted.reload} />}
      <ul className="deleted">
        {left?.map(({ name, deleted: at, until: end, protected: kept }) => (
          <li key={name}>
            <div>
              <b>{name}</b>
              <small>
                Deleted {away(at)}
                {end && `, gone for good on ${date(end)}`}
              </small>
            </div>
            <span className="buttons">
              <button aria-label={`Bring ${name} back`} aria-disabled={busy} onClick={() => bring(name)}>
                Bring back
              </button>
              {!kept && (
                <button className="purge" aria-label={`Purge ${name}`} aria-disabled={busy} onClick={() => purge(name)}>
                  Purge
                </button>
              )}
            </span>
          </li>
        ))}
      </ul>
      {!deleted.problem && !left?.length && <p className="hint">{deleted.busy ? "Asking Azure…" : "There are none. One that was deleted just now can take a moment to show up."}</p>}
      <div className="buttons">
        <p role="status">{coming ? `Bringing ${coming} back…` : going ? `Purging ${going}…` : !trouble && purged.length > 0 && `${purged.at(-1)} was purged. Its name is free again.`}</p>
        <button onClick={cancel}>Close</button>
      </div>
    </Dialog>
  );
}
