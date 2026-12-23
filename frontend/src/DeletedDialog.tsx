import { Fragment, useContext, useEffect, useRef, useState } from "react";
import { Kind, Reason, service, tried, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { away, date, moment } from "./format";
import { useLoad } from "./hooks";
import { capital, plural, roleFor, Trouble } from "./Trouble";

type Props = {
  vault: string;
  /** shown says whether it is on screen. */
  shown: boolean;
  /** back gets what is back, or nothing if something may be. */
  back: (kind?: Kind, name?: string) => void;
  /** gone gets what was purged, and what may be purged or back for all that anybody knows: nothing says of those any more that they can be brought back. */
  gone: (kind: Kind, name: string) => void;
  /** tell has the vault say something for this while it is not on screen: what is on its way, and what has come of it. Each takes the place of the one before, and no text takes it away. wrong is for what the user has to look at here. of is the thing that the text says is back or purged, which is so until the next thing happens to its name. */
  tell: (text: string, wrong?: boolean, of?: { kind: Kind; name: string }) => void;
  close: () => void;
};

const kinds = [Kind.Secret, Kind.Key, Kind.Certificate] as const;
type Listed = (typeof kinds)[number];
const recover = { [Kind.Secret]: service.RecoverSecret, [Kind.Key]: service.RecoverKey, [Kind.Certificate]: service.RecoverCertificate };
const remove = { [Kind.Secret]: service.PurgeSecret, [Kind.Key]: service.PurgeKey, [Kind.Certificate]: service.PurgeCertificate };

type Row = { kind: Listed; name: string; deleted: string };
/** called is how the window names a row. A secret goes by its name alone. */
export const called = ({ kind, name }: { kind: Kind; name: string }, the = "the") => (kind === Kind.Secret ? name : `${the} ${kind} ${name}`);
/** same tells a row by the time when it was deleted as well: another one can get its name, and be deleted later. */
const same = (a: Row, b: Row) => a.kind === b.kind && a.name === b.name && a.deleted === b.deleted;
/** unsure says whether a change has no clear answer, which is so as well of one that ends without a word of Go's. It may have been made then, so nobody is told that it went wrong. */
const unsure = (why: Problem) => why.reason === Reason.Unsure;
/** lost says whether what went wrong with a change leaves open what has become of the thing: the change may have been made all the same, or the thing is not what the list shows any more. */
const lost = (why: Problem) => [Reason.Unsure, Reason.NotFound, Reason.Other].includes(why.reason);

/**
 * DeletedDialog lists what is deleted and Azure still keeps, brings it back and
 * purges it. Azure can take minutes for that, and nobody has to wait here: what
 * is on its way goes on when the dialog is closed. So this is there as long as
 * its vault is, on screen or not. It keeps the one change that it makes at a
 * time, and says what has come of it wherever the user is by then.
 */
export function DeletedDialog({ vault, shown, back, gone, tell, close }: Props) {
  const { session } = useContext(AppContext);
  const again = `${session.connection}`;
  const [times, setTimes] = useState(0); // how often it was closed. What it lists is read anew the next time.
  // Each kind is read on its own, so that one that cannot be read does not hide the others.
  const read = {
    [Kind.Secret]: useLoad(shown ? `deleted secrets ${times}` : "", () => service.DeletedSecrets(vault), { again }),
    [Kind.Key]: useLoad(shown ? `deleted keys ${times}` : "", () => service.DeletedKeys(vault), { again }),
    [Kind.Certificate]: useLoad(shown ? `deleted certificates ${times}` : "", () => service.DeletedCertificates(vault), { again }),
  };
  const [coming, setComing] = useState<Row | null>(null); // the one that is on its way
  const [going, setGoing] = useState<Row | null>(null); // the one that is being purged
  const [purged, setPurged] = useState<Row[]>([]);
  const [returned, setReturned] = useState(""); // what has come back while this was open again, in the words for it
  const [trouble, setTrouble] = useState<{ problem: Problem; change: "recover" | "purge"; kind: Listed; name: string } | null>(null);
  const failed = useRef(false); // whether a bring-back has failed here, which may have got through all the same
  // An answer can come long after its question, to a vault that shows something else by then.
  const now = useRef({ shown, back, gone, tell, close, times });
  now.current = { shown, back, gone, tell, close, times };
  const busy = !!coming || !!going;
  // While this is not on screen, the vault says for it that something is on its way. Once it is, it says everything itself.
  useEffect(() => {
    if (shown) tell("");
    else if (coming) tell(`Bringing ${called(coming)} back…`);
    else if (going) tell(`Purging ${called(going)}…`);
  }, [shown, coming, going]);
  /** outside has the vault say what has come of something, if this is not on screen by then. */
  const outside = (text: string, wrong?: boolean, of?: Row) => now.current.shown || now.current.tell(text, wrong, of);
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

  // What it has said was about this time. What is on its way stays.
  const leave = () => {
    setTrouble(null);
    setPurged([]);
    setReturned("");
    failed.current = false;
    setTimes((n) => n + 1);
    now.current.close();
  };
  // Nothing gives these two up. It would cut off what may have left for Azure, and nobody would hear what has come of it.
  const bring = (row: Row) => {
    if (busy) return;
    setComing(row);
    setTrouble(null);
    recover[row.kind](vault, row.name).then(
      (yes) => {
        setComing(null);
        if (!yes) return outside(""); // it is not on its way any more, and there is nothing to tell
        const said = `${called(row, "The")} is back${row.kind === Kind.Certificate ? ", with its key and its secret" : ""}.`;
        now.current.back(row.kind, row.name);
        outside(said, false, row);
        if (!now.current.shown) return;
        // It closes by itself for whoever has waited in front of it since they asked. Whoever has closed it and
        // opened it again meanwhile is reading the list: for them it stays, says so, and reads what Azure keeps now.
        if (now.current.times === times) return leave();
        setReturned(said);
        read[row.kind].reload();
      },
      (e) => {
        const why = tried(e);
        setComing(null);
        failed.current = true;
        setTrouble({ problem: why, change: "recover", kind: row.kind, name: row.name });
        if (lost(why)) now.current.gone(row.kind, row.name);
        if (now.current.shown) return;
        now.current.back();
        now.current.tell(unsure(why) ? `It is not clear whether ${called(row)} is back. The deleted items say more.` : `Bringing ${called(row)} back went wrong. The deleted items say why.`, true);
      },
    );
  };
  // Go asks the user before it purges anything.
  const purge = (row: Row) => {
    if (busy) return;
    setGoing(row);
    setTrouble(null);
    remove[row.kind](vault, row.name).then(
      (yes) => {
        setGoing(null);
        if (!yes) return outside(""); // it is not on its way any more, and there is nothing to tell
        setPurged((old) => [...old, row]);
        now.current.gone(row.kind, row.name);
        setReturned(""); // this is what has come last
        outside(`${called(row, "The")} was purged. Its name is free again.`, false, row);
      },
      (e) => {
        const why = tried(e);
        setGoing(null);
        setTrouble({ problem: why, change: "purge", kind: row.kind, name: row.name });
        // It may be purged all the same, or it is not what the list shows any more.
        read[row.kind].reload();
        if (lost(why)) now.current.gone(row.kind, row.name);
        outside(unsure(why) ? `It is not clear whether ${called(row)} was purged. The deleted items say more.` : `The purge of ${called(row)} went wrong. The deleted items say why.`, true);
      },
    );
  };
  const cancel = () => {
    if (failed.current) back(); // an earlier try may have got through
    leave();
  };
  if (!shown) return null;
  return (
    <Dialog title={`Deleted items in ${vault}`} close={cancel}>
      {kept ? (
        <p>Azure keeps them for a while. Until they are gone for good, nothing else can have their names.</p>
      ) : (
        <p>{vault} has no soft delete, so it keeps nothing that is deleted. There is nothing to bring back or to purge.</p>
      )}
      {left.some((d) => d.protected) && <p className="hint">{vault} has purge protection, so nobody can purge what is deleted here. Azure removes it for good on its day.</p>}
      {left.some((d) => d.kind === Kind.Certificate) && (
        <p className="hint">A certificate comes back with its key and its secret, and takes them along when it is purged. Azure does neither for one of the two alone, so they are not in this list.</p>
      )}
      {trouble && <Trouble problem={trouble.problem} vault={vault} change={trouble.change} kind={trouble.kind} name={trouble.name} />}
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
        {/* Go asks first, and the answer may be a no. It does not say when it has asked, and this can be opened again
            long after the yes. So these are true before the yes and after it. */}
        <p role="status">
          {coming
            ? `Bringing ${called(coming)} back after your yes…`
            : going
              ? `Purging ${called(going)} after your yes…`
              : !trouble && (returned || (purged.length > 0 && `${called(purged.at(-1)!, "The")} was purged. Its name is free again.`))}
        </p>
        <button ref={closer} onClick={cancel}>
          Close
        </button>
      </div>
    </Dialog>
  );
}
