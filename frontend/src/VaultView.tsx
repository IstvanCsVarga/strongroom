import type { CancellablePromise } from "@wailsio/runtime";
import { useContext, useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import type { Target } from "./address";
import { Kind, problem as explain, Reason, service, tried, until, type Item, type Problem, type Saved, type Vault } from "./api";
import { ChangeDialog, complete, told, type Changing, type Report } from "./ChangeDialog";
import { AppContext, noFiles } from "./context";
import { ColumnsDialog } from "./ColumnsDialog";
import { CompareDialog } from "./CompareDialog";
import { CopyDialog, type Copying } from "./CopyDialog";
import { called, DeletedDialog } from "./DeletedDialog";
import { Details, type Removal, type Renewing, type Restoring } from "./Details";
import { moment } from "./format";
import { enter, shortcut, useKeys, useSearch, useWhen } from "./hooks";
import * as Icon from "./icons";
import { ImportDialog, some } from "./ImportDialog";
import { id, kinds, plural, sorted, together, useItems, type Column, type Order } from "./items";
import { KeyDialog, outcome, type Came } from "./KeyDialog";
import type { At } from "./Menu";
import { NewMenu } from "./NewMenu";
import { ProtectionDialog } from "./ProtectionDialog";
import { SecretDialog, type Writing } from "./SecretDialog";
import { Selection } from "./Selection";
import { typed } from "./Sidebar";
import { Table, type TableHandle } from "./Table";
import { capital, help, roleFor, Trouble } from "./Trouble";

/** listed names kinds at the start of a sentence. */
const listed = (these: Kind[]) => capital(these.map((k) => plural[k].toLowerCase()).join(" and "));

const none: ReadonlySet<string> = new Set();

const pause = 10_000; // between two looks at whether a vault lets the user in by now
const patience = 600_000; // which is what Azure says that new roles can take

type Props = {
  name: string;
  vault?: Vault | null; // null if Azure does not list it
  vaults: Vault[]; // all that Azure lists
  stale: number; // changes when secrets were copied here from another vault
  /** copied says that a vault may have new secrets. */
  copied: (vault: string) => void;
  active: boolean;
  visits: number; // changes when the user opens a vault
  goal: Goal | null; // the last item in this vault that they had the address of
};

/** Goal is an item whose address the user has given. Each visit is a new one, also to the same item. */
export type Goal = Target & { vault: string; visit: number };

/** report says what is in a file with secrets, and what to do about that. */
function report({ file, saved, left, formulas, refused }: Saved) {
  const text = [`${saved === 1 ? "1 secret was" : `${saved} secrets were`} saved in ${file}. Anyone who can open that file can read ${saved === 1 ? "it" : "them"}, so delete it when you are done.`];
  if (left?.length) text.push(`Not in it: ${some(left)}.`);
  if (formulas) text.push(`Excel would take ${formulas === 1 ? "1 value for a formula and run it" : `${formulas} values for formulas and run them`}, so open it in a text editor.`);
  if (refused) text.push(`Strongroom could not import this file as it is: ${refused}.`);
  return text.join(" ");
}

/** VaultView is an open vault. While another tab is active it stays, but hidden. */
export function VaultView({ name, vault, vaults, stale, copied, active, visits, goal }: Props) {
  const app = useContext(AppContext);
  const { lists, again, refresh, changed, removed } = useItems(name, app.session.connection);
  const [kind, setKind] = useState(Kind.$zero);
  const [query, setQuery] = useState("");
  const [regex, setRegex] = useState(false);
  const [caseSensitive, setCaseSensitive] = useState(false);
  const columns = app.settings.columns as Column[];
  const [wish, setOrder] = useState<Order>({ by: "name", down: false });
  // Nobody can make sense of an order by something that is not there.
  const order = useMemo<Order>(() => (wish.by === "name" || columns.includes(wish.by) ? wish : { by: "name", down: false }), [wish, columns]);
  const [choosing, choose] = useState(false); // the columns
  const [importing, setImporting] = useState(false);
  const [copying, copy] = useState<Copying | null>(null);
  const [changing, setChanging] = useState<Changing | null>(null); // several secrets, which Go deletes or switches
  const [comparing, compare] = useState(false);
  const [picked, pick] = useState(""); // the selected item, or of several the one that was selected last
  const [more, setMore] = useState(none); // all the selected ones, if they are several
  const [sought, seek] = useState(goal); // until the user turns to something else
  const [writing, write] = useState<Writing | null>(null);
  const [forging, forge] = useState(false); // a new key
  const [saved, setSaved] = useState<Item>();
  const [removal, setRemoval] = useState<Removal | null>(null);
  const [restoring, setRestoring] = useState<Restoring | null>(null);
  const [renewing, setRenewing] = useState<Renewing | null>(null);
  const [unseen, setUnseen] = useState<string[]>([]); // keys that may have a new version since their versions were read: there was no clear answer
  const [news, setNews] = useState<{ text: string; bin?: boolean; wrong?: boolean } | null>(null); // what has come of something that the user wanted
  // What the deleted items say while they are not on screen: what is on its way there, or what has come of it. That can
  // be minutes after it was asked for. It is not news: nothing else takes it away, and it takes nothing else away.
  const [word, say] = useState<{ text: string; wrong?: boolean } | null>(null);
  const [looking, look] = useState(false); // at what was deleted
  const [guarded, guard] = useState(false); // looking at how the vault is protected
  const [made, setMade] = useState(""); // the last version that the user has added
  const [kept, keep] = useState<string[]>([]); // what they have changed since the last search, which may not find it any more
  const [menu, setMenu] = useState<{ of: string | ReadonlySet<string>; at: At } | null>(null); // of an item, which its details draw, or of several, which their bar draws
  const unsay = useRef<() => void>(null); // takes away what the window says of a change of several that Go has refused
  const search = useRef<HTMLInputElement>(null);
  const reload = useRef<HTMLButtonElement>(null);
  const table = useRef<TableHandle>(null);
  const open = useRef(""); // the item whose details are drawn, for what is called long after it was made

  const everything = useMemo(() => together(lists), [lists[Kind.Secret], lists[Kind.Key], lists[Kind.Certificate]]);
  const { found, problem, settled } = useSearch(query, () => service.FindItems(name, query, { regex, caseSensitive }), [regex, caseSensitive, everything]);
  const shown = useMemo(
    () => sorted(everything.filter((i) => (!kind || i.kind === kind) && (!found || found.has(id(i)) || kept.includes(id(i)))), order),
    [everything, kind, found, order, kept],
  );
  // The secret and the key of a certificate are not in the list, but it is.
  const same = (kind: Kind) => everything.find((i) => i.kind === kind && i.name.toLowerCase() === sought?.name.toLowerCase());
  const target = sought && (same(sought.kind) ?? same(Kind.Certificate));
  // Of several, only those count that the list shows: nobody acts on what they cannot see.
  const picks = useMemo(() => (more.size ? shown.filter((i) => more.has(id(i))) : []), [more, shown]);
  const several = picks.length > 1;
  const chosen = useMemo(() => (picks.length < more.size ? new Set(picks.map(id)) : more), [picks]);
  // What has left the list has left the selection, and does not come back with it. One that is left is selected as one is.
  const one = more.size && !several ? (picks[0] ? id(picks[0]) : "") : picked;
  useEffect(() => {
    if (chosen === more) return;
    setMore(several ? chosen : none);
    pick(one);
  }, [chosen]);
  const selected = sought ? (target ? id(target) : "") : one;
  const shows = (of: Pick<Item, "kind" | "name">, drawn = open.current) => id(of) === drawn;
  const known = (kind: Kind) => lists[kind].read === again && !lists[kind].problem; // its list is whole, and from the last reading that was asked for
  const select = (id: string, all = none) => {
    // Selecting the item that is selected already is not turning to it anew. Its
    // details stay as they are, and they may show the version of an address.
    if (!id || id !== selected || all.size) seek(null);
    pick(id);
    setMore(all);
    // What went wrong with a change is about now: whoever has seen it in the details of its item and turns to
    // something has done with it. A deletion or a new version whose item was not open then has not been seen there yet.
    // A deletion without a clear answer stays until the vault has been read as well: only then is it known what has come of it.
    const seen = open.current;
    setRemoval((old) => (old?.problem && shows(old.item, seen) && (old.problem.reason !== Reason.Unsure || known(old.item.kind)) ? null : old));
    setRestoring((old) => (old?.problem ? null : old));
    setRenewing((old) => (old?.problem && shows({ kind: Kind.Key, name: old.name }, seen) ? null : old));
    setNews(null);
  };
  // The details of an item say what went wrong with a change of it. Whoever has turned to something else by then
  // hears it from the vault. unclear and refused end the sentence about what may have happened, and about what has not.
  // What is not there any more leaves the list with the next reading, and its details with it, so the vault says that to everybody.
  const apart = (of: Pick<Item, "kind" | "name">, { reason }: Problem, unclear: string, refused: string) => {
    if (shows(of) && reason !== Reason.NotFound) return;
    const text =
      reason === Reason.Unsure
        ? `It is not clear whether ${called(of)} ${unclear} Its details say more.`
        : reason === Reason.NotFound
          ? `${called(of, "The")} is not there any more. Somebody may have deleted it.`
          : `${called(of, "The")} ${refused}. Its details say why.`;
    setNews({ text, wrong: true });
  };
  // Whoever turns to another version has left the one of an address, and the details that are drawn anew later
  // do not go back to it. The visit stays: they are still the same details.
  const turned = () => seek((old) => old && { ...old, version: "" });
  // The details are about one item, and so are their buttons.
  const item = several ? undefined : shown.find((i) => id(i) === selected);
  open.current = item ? id(item) : "";
  const lost = sought && !target && ![sought.kind, Kind.Certificate].some((k) => lists[k].busy || lists[k].problem);
  useEffect(() => {
    if (!goal) return;
    seek(goal);
    pick("");
    setMore(none);
    setQuery("");
    setKind(Kind.$zero);
    keep([]);
  }, [goal]);

  // What the user has just changed about the vault takes Azure a while. The
  // vault can open in parts, because each role starts to work by itself.
  const [allowed, setAllowed] = useState<{ reason: Reason; until: number } | null>(null);
  const late = (k: Kind) => {
    const { problem, busy, items } = lists[k];
    return !!allowed && Date.now() < allowed.until && (problem ? problem.reason === allowed.reason : busy && !items.length);
  };
  const waiting = kinds.some(late);
  const reading = kinds.some((k) => lists[k].busy);
  const [opened, setOpened] = useState(false);
  useEffect(() => {
    if (!allowed || reading) return;
    setOpened(!waiting && !kinds.some((k) => lists[k].problem));
    if (!waiting) return;
    const timer = setTimeout(refresh, pause);
    return () => clearTimeout(timer);
  }, [allowed, waiting, reading]);

  const wanted = kind ? [kind] : kinds;
  const busy = wanted.some((k) => lists[k].busy);
  const missing = wanted.filter(late);
  const shut = missing.length === wanted.length;
  const broken = wanted.filter((k) => lists[k].problem && !late(k));
  const reasons = new Set(broken.map((k) => lists[k].problem!.reason));
  // Nothing to show, for one reason: say that instead of an empty table.
  const refused = broken.length === wanted.length && reasons.size === 1 && !wanted.some((k) => lists[k].items.length) && lists[broken[0]].problem;
  const drawn = !shut && !refused; // the list, and with it the details of an item and the bar of several
  // What takes the details of an item away takes its menu along, and that does not come back with them.
  // Nor does the menu of several rows, once they are not the same rows any more. Neither comes back with a
  // list that was away, as while the vault waits for Azure.
  const about = !active || !drawn ? "" : several ? chosen : item ? selected : "";
  useEffect(() => setMenu((old) => (old?.of === about ? old : null)), [about]);

  const [allowing, setAllowing] = useState(false);
  const allow = (label: string, reason: Reason, change: (vault: string) => CancellablePromise<boolean>) => ({
    label: allowing ? "Asking Azure…" : label,
    run: () => {
      if (allowing) return;
      setAllowing(true);
      const done = (yes?: boolean) => {
        setAllowing(false);
        if (!yes) return;
        setAllowed({ reason, until: Date.now() + patience });
        refresh();
      };
      change(name).then(done, (e) => {
        done();
        app.fail(e);
        if (explain(e).reason === Reason.Unsure) refresh(); // only the vault knows whether it worked
      });
    },
  });
  // Only a vault that Azure lists can be changed.
  const fix = !vault
    ? undefined
    : refused && refused.reason === Reason.NoRole
      ? allow("Give yourself access", Reason.NoRole, service.GrantAccess)
      : refused && refused.reason === Reason.Firewall && refused.public
        ? allow("Let this address through", Reason.Firewall, service.AllowAddress)
        : undefined;

  const nothing = (shut || !!refused) && !kind; // also nothing to search in
  useEffect(() => {
    // A vault can open long after it was asked for, behind a dialog that is no vault's: the settings, the tenants
    // or the look inside all vaults. It is in view then, and the keyboard stays with whoever uses that dialog.
    if (active && !document.querySelector("dialog[open]")) (nothing ? reload : search).current?.focus();
  }, [active, visits]);
  // What was selected is not what the user is looking for now.
  const type = (text: string) => {
    setQuery(text);
    select("");
    keep([]);
  };
  // These are about the search, so the user can go on typing afterwards.
  const toggle = (set: (on: (was: boolean) => boolean) => void) => () => {
    set((was) => !was);
    keep([]);
    search.current?.focus();
  };
  const clear = () => {
    setQuery("");
    search.current?.focus();
  };
  const create = () => nothing || write({});
  const many = () => {
    write(null);
    setImporting(true);
  };
  // Nothing that the user was looking for before may hide what they have just made.
  const present = (name: string, of = Kind.Secret) => {
    setQuery("");
    if (kind !== of) setKind(Kind.$zero);
    select(`${of}/${name}`);
  };
  const save = (secret?: Item) => {
    const { item, edit, older } = writing!;
    setSaved(secret);
    changed(older ? undefined : secret);
    if (item) keep([...kept, id(item)]);
    if (secret && item && !edit) {
      setMade(secret.version);
      turned();
    }
    if (!secret || item) return;
    present(secret.name);
  };
  const forged = (key: Item) => {
    changed(key);
    present(key.name, Kind.Key);
    setNews({ text: `The key ${key.name} was created.` });
  };
  // Azure may have made a key if there was no clear answer to it, or if somebody gave up while Go asked. Only the
  // vault can tell: its list of keys, whole, from a reading that was asked for afterwards. Until that is there, the
  // key stays in doubt, also when its dialog is closed, and the dialog asks for none of its name. Then the vault
  // says what has come of it: whoever has closed the dialog is at something else by now, and stays there.
  const [doubts, setDoubts] = useState<string[]>([]); // by the names that were asked for
  const [came, setCame] = useState<Came[]>([]); // what the last such reading has said about each
  const doubt = (key: string) => {
    setDoubts((old) => [...old, key]);
    setNews({ text: `The key ${key} may have been created. Strongroom reads the vault again to see whether it is there.`, wrong: true });
    refresh(); // which names a new reading, so the list that is there is not taken for it
  };
  const keyList = lists[Kind.Key];
  const fresh = keyList.read === again;
  useEffect(() => {
    if (!doubts.length || !fresh || keyList.problem) return;
    const now = doubts.map((name) => ({ name, key: keyList.items.find((i) => i.name.toLowerCase() === name.toLowerCase()) }));
    setDoubts([]);
    setCame(now);
    setNews({ text: now.map(outcome).join(" "), wrong: now.some((c) => !c.key) });
  }, [fresh, keyList]);
  // A key and a certificate say what they are: a secret can have their name.
  const deleted = ({ kind, name: thing }: Item) => {
    setRemoval(null);
    setNews({ text: `${called({ kind, name: thing }, "The")} was deleted${kind === Kind.Certificate ? ", with its key and its secret" : ""}. For a while it can be brought back.`, bin: true });
    removed([thing], kind);
    // It is not missing. The address of a certificate's key or secret has led to the certificate.
    seek((old) => (old && (old.kind === kind || kind === Kind.Certificate) && old.name.toLowerCase() === thing.toLowerCase() ? null : old));
  };
  // A deletion without a clear answer may have worked. Only the vault can tell: once the list of that kind is there
  // without the thing, it was deleted. Its row goes then, and with it the details that have said that nobody knows.
  const maybe = removal?.problem?.reason === Reason.Unsure ? removal.item : undefined;
  const its = maybe && lists[maybe.kind];
  useEffect(() => {
    if (maybe && known(maybe.kind) && !its!.items.some((i) => i.name === maybe.name)) deleted(maybe);
  }, [its, again]);
  // Go asks the user before it deletes anything.
  const remove = (gone: Item) => {
    if (removal && !removal.problem) return;
    const { kind, name: thing } = gone;
    setRemoval({ item: gone });
    setNews(null);
    const call = kind === Kind.Key ? service.DeleteKey : kind === Kind.Certificate ? service.DeleteCertificate : service.DeleteSecret;
    call(name, thing).then(
      (yes) => (yes ? deleted(gone) : setRemoval(null)),
      (e) => {
        const problem = tried(e);
        setRemoval({ item: gone, problem });
        // It may have worked all the same, or the thing is not what the window shows any more.
        if ([Reason.Unsure, Reason.NotFound, Reason.Other].includes(problem.reason)) refresh();
        apart(gone, problem, "was deleted: it may be gone.", "was not deleted");
      },
    );
  };
  // Go asks the user once for all of them, and says at the end what has come of each. What it refuses before it
  // asks, such as more of them than its question can name, leaves the selection as it is.
  const change = (how: Changing["how"], names: string[]) => {
    if (changing) return;
    setChanging({ how, names });
    setNews(null);
    unsay.current?.(); // what Go has refused before is not about this one
    const call: Promise<Report | null> = how === "delete" ? service.DeleteSecrets(name, names) : service.EnableSecrets(name, names, how === "on");
    call.then(
      (done) => {
        if (!done) return setChanging(null); // the user has said no, or stop before Go could ask
        // Azure can still list a deleted secret for a moment, as after one deletion.
        if (how === "delete") removed(done.done ?? []);
        else refresh();
        if (!complete(done)) return setChanging({ how, names, done });
        setChanging(null);
        setNews({ text: told(how, done.done!) + (how === "delete" ? ` For a while ${done.done!.length === 1 ? "it" : "they"} can be brought back.` : ""), bin: how === "delete" });
      },
      (e) => {
        setChanging(null);
        unsay.current = app.fail(e);
        // What Go refuses comes with its reason, and it has not begun then. Anything else is no answer of Go,
        // so nobody knows how far it has come, and only the vault can tell.
        if (!(e as { cause?: unknown } | undefined)?.cause) refresh();
      },
    );
  };
  // Go asks the user, fetches the older value and saves it. None of that comes here.
  const restore = async (secret: string, { version, created }: Item) => {
    if (restoring && !restoring.problem) return false;
    setRestoring({ name: secret, version });
    try {
      const made = await service.MakeCurrent(name, secret, version);
      setRestoring(null);
      if (!made) return false;
      changed(made);
      turned();
      keep((old) => [...old, id(made)]);
      setNews({ text: `${secret} has its value from ${moment(created)} again.` });
      return true;
    } catch (e) {
      const problem = explain(e);
      setRestoring({ name: secret, version, problem });
      // It may have worked all the same, or the secret is not what the window shows any more.
      if ([Reason.Unsure, Reason.NotFound, Reason.Disabled, Reason.Other].includes(problem.reason)) refresh();
      return false;
    }
  };
  // Go asks the user, and says what the new version is like: as the current one. The page only names the key.
  const renew = async (key: string) => {
    if (renewing && !renewing.problem) return false;
    setRenewing({ name: key });
    setNews(null);
    try {
      const made = await service.NewKeyVersion(name, key);
      setRenewing(null);
      if (!made) return false;
      changed(made);
      // As turned does, if the details are still those of this key: the user may have followed another address meanwhile.
      seek((old) => (old?.kind === Kind.Key && old.name.toLowerCase() === key.toLowerCase() ? { ...old, version: "" } : old));
      setNews({ text: `The key ${key} has a new version.` });
      return true;
    } catch (e) {
      const problem = tried(e);
      setRenewing({ name: key, problem });
      // It may have worked all the same, or the key is not what the window shows any more.
      if ([Reason.Unsure, Reason.NotFound, Reason.Other].includes(problem.reason)) refresh();
      if (problem.reason === Reason.Unsure) setUnseen((old) => [...old.filter((k) => k !== key), key]);
      apart({ kind: Kind.Key, name: key }, problem, "got a new version: it may have one.", "got no new version");
      return false;
    }
  };
  const back = (of?: Kind, thing?: string) => {
    refresh();
    // Whoever has closed the deleted items is at something else by now, and stays there. Those tell in their own line that it is back.
    if (!of || !thing || !looking) return;
    if (active) present(thing, of);
    setNews({ text: of === Kind.Certificate ? `${thing} is back, with its key and its secret.` : `${thing} is back.` });
  };
  // One deletion is on its way in a vault at a time, and one new version of a key. Until its answer is there, which can
  // take minutes, the buttons of the other items do nothing for the same, and say what they wait for.
  const held = item && {
    remove: removal && !removal.problem && id(removal.item) !== id(item) ? `Strongroom is deleting ${called(removal.item)}. This has to wait until that is done.` : undefined,
    renew: renewing && !renewing.problem && !shows({ kind: Kind.Key, name: renewing.name }, id(item)) ? `Strongroom is making a new version of the key ${renewing.name}. This has to wait until that is done.` : undefined,
  };
  // What the list shows can be saved or copied, once it is certain that it shows all.
  const own = shown.filter((i) => i.kind === Kind.Secret && !i.managed).map((i) => i.name);
  const [exporting, setExporting] = useState(false);
  const whole = own.length > 0 && settled && !problem && !lists[Kind.Secret].busy && !lists[Kind.Secret].problem;
  const forbidden = noFiles(app);
  const canExport = whole && !exporting && !forbidden;
  // What has come from another vault is not in the list yet.
  useEffect(() => {
    if (stale) refresh();
  }, [stale]);
  const asking = useRef<AbortController>(null);
  useEffect(() => () => asking.current?.abort(), []);
  const toFile = (names: string[]) => {
    setExporting(true);
    setNews(null);
    const stop = (asking.current = new AbortController());
    until(stop.signal, service.ExportSecrets(name, names)).then(
      (done) => {
        setExporting(false);
        if (done) setNews({ text: report(done) });
      },
      (e) => {
        if (stop.signal.aborted) return;
        setExporting(false);
        app.fail(e);
      },
    );
  };
  useKeys(
    active
      ? {
          "mod+n": create,
          "mod+f": () => enter(search.current),
          "mod+r": refresh,
          f5: refresh,
          escape: () => (selected || sought || several ? select("") : setQuery("")),
        }
      : {},
  );
  const asked = JSON.stringify([query, regex, caseSensitive, kind, order]);
  const toTable = useWhen(settled && (!busy || shown.length > 0), asked, () => table.current?.enter());
  const keys = (e: KeyboardEvent) => {
    if (e.key === "ArrowDown" || e.key === "Enter") {
      e.preventDefault();
      toTable();
    }
  };

  return (
    <>
      <section className="open-vault" role="tabpanel" hidden={!active} aria-label={name}>
        <header>
          <div>
            <h1>{name}</h1>
            <p>
              {vault && [vault.subscription, vault.resourceGroup, vault.location].filter(Boolean).map((text, i) => <bdi key={i}>{text}</bdi>)}
              {vault === null && "Opened by name. Azure does not list it for you in this tenant."}
            </p>
          </div>
          {!nothing && (
            <button title={`New secret (${shortcut("mod", "N")})`} onClick={create}>
              <Icon.Plus />
              New secret
            </button>
          )}
          {!nothing && <NewMenu entries={[{ label: "New key…", run: () => forge(true) }]} />}
          {!nothing && (
            <button className="quiet" aria-label="Save secrets to a file" title={forbidden || "Save the secrets in the list to a file"} aria-disabled={!canExport} onClick={() => canExport && toFile(own)}>
              <Icon.Download />
            </button>
          )}
          {!nothing && (
            <button className="quiet" aria-label="Copy secrets to another vault" title="Copy the secrets in the list to another vault" aria-disabled={!whole} onClick={() => whole && copy({ names: own })}>
              <Icon.Into />
            </button>
          )}
          {!nothing && (
            <button className="quiet" aria-label="Compare secrets with another vault" title="Compare the secrets with those of another vault" onClick={() => compare(true)}>
              <Icon.Sides />
            </button>
          )}
          {!nothing && (
            <button className="quiet" aria-label="Deleted items" title="Deleted items" onClick={() => look(true)}>
              <Icon.Bin />
            </button>
          )}
          <button ref={reload} className="quiet" aria-label="Refresh" title={`Refresh (${shortcut("mod", "R")})`} data-busy={busy} onClick={refresh}>
            <Icon.Refresh />
          </button>
          {vault && (
            <button className="quiet" aria-label={`How ${name} is protected`} title="How this vault is protected" onClick={() => guard(true)}>
              <Icon.Shield />
            </button>
          )}
          {vault && (
            <button className="quiet" aria-label="Open in the Azure portal" title="Open in the Azure portal" onClick={() => void service.OpenPortal(name, Kind.$zero, "").then(null, app.fail)}>
              <Icon.Outside />
            </button>
          )}
        </header>
        <div className="bar" hidden={nothing}>
          <div className="segments" role="group" aria-label="Kind">
            {[Kind.$zero, ...kinds].map((k) => {
              const count = everything.filter((i) => !k || i.kind === k).length;
              const more = (k ? [k] : kinds).some((k) => lists[k].busy || late(k));
              const failed = k && lists[k].problem && !late(k);
              return (
                <button key={k} aria-pressed={kind === k} onClick={() => setKind(k)}>
                  {plural[k]} {!failed && <small>{`${count || !more ? count.toLocaleString("en") : ""}${more ? "…" : ""}`}</small>}
                  {failed && <Icon.Warning />}
                </button>
              );
            })}
          </div>
          <label className="search">
            <Icon.Search />
            <input ref={search} type="search" {...typed} maxLength={256} aria-label={`Find in ${name}`} placeholder="Find by name, tag or type" value={query} onChange={(e) => type(e.target.value)} onKeyDown={keys} />
            <button aria-pressed={caseSensitive} aria-label="Match case" title="Match case" onClick={toggle(setCaseSensitive)}>
              Aa
            </button>
            <button aria-pressed={regex} aria-label="Regular expression" title="Regular expression" onClick={toggle(setRegex)}>
              .*
            </button>
          </label>
        </div>
        <div role="status" aria-atomic="false">
          {shut && <p className="unseen">Waiting for Azure to let you in</p>}
          {opened && <p className="unseen">{name} is open now</p>}
          {saved && (
            <p key={saved.updated} className="unseen">
              {saved.name} was saved
            </p>
          )}
          {news && (
            <p className={news.wrong ? "partly" : "partly done"}>
              {news.wrong && <Icon.Warning />}
              <span>{news.text}</span>
              {news.bin && <button onClick={() => look(true)}>Deleted items</button>}
            </p>
          )}
          {word && (
            <p className={word.wrong ? "partly" : "partly done"}>
              {word.wrong && <Icon.Warning />}
              <span>{word.text}</span>
              {word.wrong && <button onClick={() => look(true)}>Deleted items</button>}
            </p>
          )}
          {problem ? <p className="partly">{capital(problem.message)}</p> : found && settled && <p className="unseen">{shown.length || "Nothing"} found</p>}
          {several && drawn && <p className="unseen">{picks.length.toLocaleString("en")} selected</p>}
          {lost && (
            <p className="partly">
              <Icon.Warning />
              <span>
                There is no {sought.kind} called {sought.name} in this vault.
              </span>
            </p>
          )}
          {missing.length > 0 && !shut && (
            <p className="partly">
              <Icon.Warning />
              <span>{listed(missing)} are still missing. They come by themselves, as soon as Azure lets you see them.</span>
            </p>
          )}
          {!refused &&
            [...reasons].map((reason) => {
              const these = broken.filter((k) => lists[k].problem!.reason === reason);
              const some = these.some((k) => lists[k].items.length);
              return (
                <p key={reason} className="partly">
                  <Icon.Warning />
                  <span>
                    {listed(these)} are {some ? "incomplete" : "missing"}. {help(lists[these[0]].problem!, name, app).title}.
                  </span>
                  <button onClick={some ? refresh : () => setKind(these[0])}>{some ? "Try again" : "Details"}</button>
                </p>
              );
            })}
        </div>
        {shut ? (
          <div className="refused">
            <h2>Waiting for Azure to let you in</h2>
            <p>
              {allowed!.reason === Reason.Firewall
                ? "The firewall has its new rule. It can take a few minutes until it works."
                : "You have the roles now. It can take up to ten minutes until they work."}{" "}
              The vault opens here by itself.
            </p>
          </div>
        ) : refused ? (
          <div className="refused">
            <Trouble problem={refused} vault={name} role={roleFor(kind)} fix={fix} retry={refresh} />
          </div>
        ) : (
          <div className="listed">
            <div className="contents">
              <Table vault={name} items={shown} busy={busy} asked={asked} columns={columns} choose={() => choose(true)} order={order} sort={setOrder} selected={selected} several={several ? chosen : none} select={select} menu={(of, at) => setMenu({ of: of || chosen, at })} handle={table}>
                {busy ? (
                  <div className="skeleton">
                    <span className="unseen">Loading {name}…</span>
                    {[38, 52, 30, 44, 60, 36, 48].map((width, i) => (
                      <i key={i} style={{ width: `${width}%` }} />
                    ))}
                  </div>
                ) : found ? (
                  <div className="empty">
                    <h2>No match</h2>
                    <p>{kind ? `None of the ${plural[kind].toLowerCase()} match what you typed.` : "Nothing in this vault matches what you typed."}</p>
                    <button onClick={clear}>Clear search</button>
                  </div>
                ) : (
                  !broken.length &&
                  !missing.length && (
                    <div className="empty">
                      <h2>{kind ? `No ${plural[kind].toLowerCase()} in this vault` : "This vault is empty"}</h2>
                    </div>
                  )
                )}
              </Table>
              {active && item && <Details key={`${selected} ${sought?.visit ?? ""}`} version={sought?.version} turned={turned} vault={name} item={item} again={again} made={made} write={write} copy={() => copy({ names: [item.name], one: true })} remove={() => remove(item)} removal={removal && id(removal.item) === id(item) ? removal : undefined} restore={(v) => restore(item.name, v)} restoring={restoring?.name === item.name ? restoring : undefined} renew={() => renew(item.name)} renewing={item.kind === Kind.Key && renewing?.name === item.name ? renewing : undefined} seen={item.kind === Kind.Key && unseen.includes(item.name) ? () => setUnseen((old) => old.filter((k) => k !== item.name)) : undefined} held={held} menu={menu?.of === selected ? { at: menu.at, close: () => setMenu(null) } : undefined} close={() => select("")} />}
            </div>
            {/* Below the list and across it, so that the rows stay where they are. What is selected is certain, also in a list that is not
                complete. It is in one element with the list, so the keyboard goes on in the list when the bar goes away with it. */}
            {several && (
              <Selection
                items={picks}
                saving={exporting}
                copy={(names) => copy({ names, picked: true })}
                save={toFile}
                change={change}
                clear={() => select("")}
                menu={menu?.of === chosen ? { at: menu.at, close: () => setMenu(null) } : undefined}
              />
            )}
          </div>
        )}
        {/* Not a part of the details, which can go away while the user types. */}
        {active && choosing && <ColumnsDialog close={() => choose(false)} />}
        <DeletedDialog vault={name} shown={active && looking} back={back} tell={(text, wrong) => say(text ? { text, wrong } : null)} close={() => look(false)} />
        {active && guarded && <ProtectionDialog vault={name} close={() => guard(false)} />}
        {active && writing && <SecretDialog vault={name} {...writing} saved={save} many={many} close={() => write(null)} />}
        {active && forging && <KeyDialog vault={name} doubts={doubts} unread={doubts.length && fresh ? keyList.problem : undefined} came={came} doubt={doubt} made={forged} refresh={refresh} close={() => forge(false)} />}
      </section>
      {/* While Go creates secrets, only these two can stop it and say what it has done. They are not in what is hidden with the tab, so they stay whatever becomes of that. The workspace keeps a vault that opens late from taking over meanwhile. */}
      {importing && <ImportDialog vault={name} changed={refresh} close={() => setImporting(false)} />}
      {copying && <CopyDialog vault={name} {...copying} vaults={vaults} changed={copied} close={() => copy(null)} />}
      {/* Nor is this one, while Go deletes several secrets or switches them, and while it says what has come of them. */}
      {changing && <ChangeDialog vault={name} {...changing} close={() => setChanging(null)} />}
      {/* Nor is this one, which can have a copy on its way too, and values that somebody has agreed to have read. */}
      {comparing && <CompareDialog vault={name} vaults={vaults} changed={copied} close={() => compare(false)} />}
    </>
  );
}
