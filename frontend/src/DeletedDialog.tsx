import { Fragment, useContext, useEffect, useRef, useState } from "react";
import { Kind, problem, Reason, service, until, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { away, date, moment } from "./format";
import { useLoad } from "./hooks";
import { capital, plural, roleFor, Trouble } from "./Trouble";

type Props = {
  vault: string;
  /** back gets what is back, or nothing if something may be. */
  back: (kind?: Kind, name?: string) => void;
  close: () => void;
};

const kinds = [Kind.Secret, Kind.Key, Kind.Certificate] as const;
type Listed = (typeof kinds)[number];
const recover = { [Kind.Secret]: service.RecoverSecret, [Kind.Key]: service.RecoverKey, [Kind.Certificate]: service.RecoverCertificate };
const remove = { [Kind.Secret]: service.PurgeSecret, [Kind.Key]: service.PurgeKey, [Kind.Certificate]: service.PurgeCertificate };

type Row = { kind: Listed; name: string; deleted: string };
/** called is how the window names a row. A secret goes by its name alone. */
const called = ({ kind, name }: Pick<Row, "kind" | "name">, the = "the") => (kind === Kind.Secret ? name : `${the} ${kind} ${name}`);
/** same tells a row by the time when it was deleted as well: another one can get its name, and be deleted later. */
const same = (a: Row, b: Row) => a.kind === b.kind && a.name === b.name && a.deleted === b.deleted;

/** DeletedDialog lists what is deleted and Azure still keeps, brings it back and purges it. */
export function DeletedDialog({ vault, back, close }: Props) {
  const { session } = useContext(AppContext);
  const again = `${session.connection}`;
  // Each kind is read on its own, so that one that cannot be read does not hide the others.
  const read = {
    [Kind.Secret]: useLoad("deleted secrets", () => service.DeletedSecrets(vault), { again }),
    [Kind.Key]: useLoad("deleted keys", () => service.DeletedKeys(vault), { again }),
    [Kind.Certificate]: useLoad("deleted certificates", () => service.DeletedCertificates(vault), { again }),
  };
  const [coming, setComing] = useState<Row | null>(null); // the one that is on its way
  const [going, setGoing] = useState<Row | null>(null); // the one that is being purged
  const [purged, setPurged] = useState<Row[]>([]);
  const [trouble, setTrouble] = useState<{ problem: Problem; change: "recover" | "purge"; kind: Listed } | null>(null);
  const tried = useRef(false); // whether a bring-back has failed here, which may have got through all the same
  const asking = useRef<AbortController>(null);
  useEffect(() => () => asking.current?.abort(), []);
  const busy = !!coming || !!going;
  // The last one that was deleted is first, whatever its kind.
  const left = kinds
    .flatMap((kind) => (read[kind].value ?? []).map((d) => ({ ...d, kind })))
    .filter((d) => !purged.some((p) => same(p, d)))
    .sort((a, b) => Date.parse(b.deleted) - Date.parse(a.deleted));
  // A row that leaves takes the keyboard with it, and a dialog does not get it back by itself.
  const closer = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (document.activeElement === document.body) closer.current?.focus();
  }, [left.length]);
  const unread = kinds.filter((kind) => read[kind].problem);
  const kept = !unread.some((kind) => read[kind].problem!.reason === Reason.NotKept);

  const bring = (row: Row) => {
    if (busy) return;
    setComing(row);
    setTrouble(null);
    const stop = (asking.current = new AbortController());
    until(stop.signal, recover[row.kind](vault, row.name)).then(
      (yes) => {
        setComing(null);
        if (!yes) return;
        back(row.kind, row.name);
        close();
      },
      (e) => {
        if (stop.signal.aborted) return;
        setComing(null);
        tried.current = true;
        setTrouble({ problem: problem(e), change: "recover", kind: row.kind });
      },
    );
  };
  // Go asks the user before it purges anything.
  const purge = (row: Row) => {
    if (busy) return;
    setGoing(row);
    setTrouble(null);
    const stop = (asking.current = new AbortController());
    until(stop.signal, remove[row.kind](vault, row.name)).then(
      (yes) => {
        setGoing(null);
        if (yes) setPurged((old) => [...old, row]);
      },
      (e) => {
        if (stop.signal.aborted) return;
        setGoing(null);
        setTrouble({ problem: problem(e), change: "purge", kind: row.kind });
        // It may be purged all the same, or it is not what the list shows any more.
        read[row.kind].reload();
      },
    );
  };
  const cancel = () => {
    if (going) return; // the purge may have left for Azure, and what comes of it shows here
    if (coming || tried.current) back(); // it may be too late, or an earlier try may have got through
    close();
  };
  return (
    <Dialog title={`Deleted items in ${vault}`} close={cancel} stay={!!going}>
      {kept ? (
        <p>Azure keeps them for a while. Until they are gone for good, nothing else can have their names.</p>
      ) : (
        <p>{vault} has no soft delete, so it keeps nothing that is deleted. There is nothing to bring back or to purge.</p>
      )}
      {left.some((d) => d.protected) && <p className="hint">{vault} has purge protection, so nobody can purge what is deleted here. Azure removes it for good on its day.</p>}
      {left.some((d) => d.kind === Kind.Certificate) && (
        <p className="hint">A certificate comes back with its key and its secret, and takes them along when it is purged. Azure does neither for one of the two alone, so they are not in this list.</p>
      )}
      {trouble && <Trouble problem={trouble.problem} vault={vault} change={trouble.change} kind={trouble.kind} />}
      {kept &&
        unread.map((kind) => (
          <Fragment key={kind}>
            <p>The deleted {plural(kind)} could not be listed.</p>
            <Trouble problem={read[kind].problem!} vault={vault} role={roleFor(kind)} retry={read[kind].reload} />
          </Fragment>
        ))}
      <ul className="deleted">
        {left.map(({ kind, name, deleted: at, until: end, protected: guarded }) => (
          <li key={`${kind}/${name}`}>
            <div>
              <b>{name}</b>
              <span className="badge">{capital(kind)}</span>
              <small title={moment(at) && `Deleted on ${moment(at)}`}>
                Deleted{moment(at) ? ` ${away(at)}` : ", Azure does not say when"}
                {end && `, gone for good on ${date(end)}`}
              </small>
            </div>
            <span className="buttons">
              <button aria-label={`Bring ${called({ kind, name })} back`} aria-disabled={busy} onClick={() => bring({ kind, name, deleted: at })}>
                Bring back
              </button>
              {!guarded && (
                // Go purges nothing without that time, so there is nothing to ask for.
                <button
                  className="purge"
                  aria-label={`Purge ${called({ kind, name })}`}
                  aria-disabled={busy || !moment(at)}
                  title={moment(at) ? undefined : "Azure does not say when it was deleted, and only that tells it from another one of its name."}
                  onClick={() => moment(at) && purge({ kind, name, deleted: at })}
                >
                  Purge
                </button>
              )}
            </span>
          </li>
        ))}
      </ul>
      {/* Each kind arrives by itself, and rows that come late should not surprise anybody. */}
      {left.length > 0 && kinds.some((kind) => read[kind].busy) && <p className="hint">Asking Azure. This list may still change.</p>}
      {kept && !unread.length && !left.length && (
        <p className="hint">{kinds.some((kind) => read[kind].busy) ? "Asking Azure…" : "There are none. One that was deleted just now can take a moment to show up."}</p>
      )}
      <div className="buttons">
        {/* Go's question is open at first, and the answer to it may be a no. */}
        <p role="status">
          {coming
            ? `Bringing ${called(coming)} back, once you have said yes…`
            : going
              ? `Purging ${called(going)}, once you have said yes…`
              : !trouble && purged.length > 0 && `${called(purged.at(-1)!, "The")} was purged. Its name is free again.`}
        </p>
        <button ref={closer} aria-disabled={!!going} title={going ? "A purge is on its way. Its outcome shows here in a moment." : undefined} onClick={cancel}>
          Close
        </button>
      </div>
    </Dialog>
  );
}
