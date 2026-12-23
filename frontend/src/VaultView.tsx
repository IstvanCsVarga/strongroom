import type { CancellablePromise } from "@wailsio/runtime";
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent } from "react";
import { ActivateDialog } from "./ActivateDialog";
import type { Target } from "./address";
import { Kind, Level, Reason, service, tried, until, type Eligibility, type Item, type Problem, type Saved, type Vault, type Want } from "./api";
import { CertificateDialog } from "./CertificateDialog";
import { CertificateFileDialog } from "./CertificateFileDialog";
import { ChangeDialog, complete, told, type Changing, type Report } from "./ChangeDialog";
import { AppContext, noFiles } from "./context";
import { ColumnsDialog } from "./ColumnsDialog";
import { CompareDialog } from "./CompareDialog";
import { CopyDialog, type Copying } from "./CopyDialog";
import { called, DeletedDialog } from "./DeletedDialog";
import { Details, type Removal, type Renewing, type Restoring } from "./Details";
import { lately } from "./Dialog";
import { Edge, sizes, useDragged } from "./Edge";
import { moment } from "./format";
import { enter, shortcut, useCalls, useKeys, useLoad, useSearch, useWhen, type Loaded } from "./hooks";
import * as Icon from "./icons";
import { ImportDialog, some } from "./ImportDialog";
import { id, kinds, named, plural, sorted, together, unanswered, useItems, type Column, type Order } from "./items";
import { KeyDialog, ours, outcome, unsettled, type Came, type Doubt } from "./KeyDialog";
import type { At } from "./Menu";
import { NewMenu } from "./NewMenu";
import { PolicyDialog } from "./PolicyDialog";
import { ProtectionDialog } from "./ProtectionDialog";
import { SecretDialog, type Writing } from "./SecretDialog";
import { Selection } from "./Selection";
import { typed } from "./Sidebar";
import { Table, type TableHandle } from "./Table";
import { capital, help, roleFor, Trouble, type Closed } from "./Trouble";

/** listed names kinds at the start of a sentence. */
const listed = (these: Kind[]) => capital(named(these));

const none: ReadonlySet<string> = new Set();

const noRoles: Eligibility = { roles: [], problem: null };

const pause = 10_000; // between two looks at whether a vault lets the user in by now
const patience = 600_000; // which is what Azure says that new roles can take

/**
 * Wait is for a change that Azure takes a while to act on: what the vault refuses for until then, until when the
 * window looks, and Go's words about the change if it has any. A quiet one is for what the vault listed when the
 * change was made: nobody hears that it has opened, unless the vault has kept it back since.
 */
type Wait = { reason: Reason; until: number; says?: string; quiet?: boolean };
/**
 * Line is what the vault says of a key or a certificate that Azure may have made, or has begun to make. has tells
 * whether it says that the vault has the thing, or that it does not, or not yet. A line that says either is true
 * until a whole list from a later reading says otherwise. One that says neither waits for no list. stays is for a
 * line that says that the thing may have been made, is still being made, or that nobody can tell what has come of
 * it: Escape does not take that away.
 */
type Line = Pick<Item, "kind" | "name"> & { text: string; wrong?: boolean; has?: boolean; stays?: boolean };
/** unsure is such a line for a thing that Azure may have made, until a reading of the vault tells. */
const unsure = (of: Doubt): Line => ({ kind: of.kind, name: of.name, text: `${called(of, "The")} may have been ${of.imported ? "imported" : "created"}. Strongroom reads the vault again to see whether it is there.`, wrong: true, stays: true });
/** thing is what such a line is about. To Azure a name is the same one in any capitals. */
const thing = (of: Pick<Item, "kind" | "name">) => id(of).toLowerCase();

/** promised is what the window says of a change while all in view waits for it. */
const promised = (wait: Wait) =>
  wait.says ?? (wait.reason === Reason.Firewall ? "The firewall has its new rule. It can take a few minutes until it works." : "You have the roles now. It can take up to ten minutes until they work.");

/**
 * soon is what the refusal of a value means in the ten minutes after the user has got a role that reads values:
 * Azure may not act on that role yet. It says nothing of the role itself. The refusal can stay on screen for
 * longer than the role is active, and what it says has to be true for as long.
 */
export const soon = { title: "Azure does not let you read this value yet", text: "A new role can take up to ten minutes until it works. Try again in a little while." };

type Props = {
  name: string;
  vault?: Vault | null; // null if Azure does not list it
  vaults: Vault[]; // all that Azure lists
  stale: number; // changes when secrets were copied here from another vault
  /** copied says that a vault may have new secrets. */
  copied: (vault: string) => void;
  active: boolean;
  /** missed says that the vault has said what has come of something while another one was in view. */
  missed: () => void;
  room: number; // how wide the vault is
  visits: number; // changes when the user opens a vault
  goal: Goal | null; // the last item in this vault that they had the address of
  due: number; // until when Azure can take to act on a role that reads the values of this vault
  /** delay says that the user has got such a role, and until when Azure can take. */
  delay: (until: number) => void;
  doubts: Doubt[]; // the keys and certificates that Azure may have made in this vault, by the names that were asked for
  /** doubting changes those. */
  doubting: (change: (old: Doubt[]) => Doubt[]) => void;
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
export function VaultView({ name, vault, vaults, stale, copied, active, missed, room, visits, goal, due, delay, doubts, doubting }: Props) {
  const app = useContext(AppContext);
  const { lists, again, refresh, check, looks, changed, removed } = useItems(name, app.session.connection);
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
  const [forging, forge] = useState<"" | "key" | "certificate" | "file">(""); // what is about to be made: a key, a certificate, or a certificate from a file
  const [saved, setSaved] = useState<Item>();
  const [removal, setRemoval] = useState<Removal | null>(null);
  const [restoring, setRestoring] = useState<Restoring | null>(null);
  const [renewing, setRenewing] = useState<Renewing | null>(null);
  const [unseen, setUnseen] = useState<string[]>([]); // keys that may have a new version since their versions were read: there was no clear answer
  // What has come of something that the user wanted. Go's words about a change that Azure takes a moment to act on
  // are news until then at most. News of a deletion says that what was deleted can be brought back, and offers the
  // deleted items for it: bin is what that is about. News that a key or a certificate was made says that the vault
  // has it: has is that thing. stays is for news that a change may have been made: Escape does not take that away.
  const [news, setNews] = useState<{ text: string; bin?: string[]; has?: Pick<Item, "kind" | "name">; wrong?: boolean; stays?: boolean; until?: number } | null>(null);
  // That is over once one of them is back or purged, wherever the user is by then and whatever else says so, and
  // once nobody knows whether one of them is: after a purge or a bring-back of it that may have been made.
  const out = (kind: Kind, name: string) => setNews((old) => (old?.bin?.includes(thing({ kind, name })) ? null : old));
  // What the deleted items say while they are not on screen: what is on its way there, or what has come of it. That can
  // be minutes after it was asked for. It is not news: nothing else that the vault says takes it away, and it takes
  // nothing else away.
  const [word, say] = useState<{ text: string; wrong?: boolean; of?: string } | null>(null);
  // That a thing is back, or that its name is free again, is so until the next thing happens to its name here: it
  // is deleted, or something of its kind is made or saved under it. of is that thing, and those words go then.
  const moved = (of: Pick<Item, "kind" | "name">) => say((old) => (old?.of === thing(of) ? null : old));
  // What the vault says of the keys and certificates that Azure may have made, or has begun to make: that nobody
  // knows, and then what has come of each. That can be while a dialog is open or another tab is in view. It is not
  // news either: nothing else that the vault says takes a line away, and no line takes anything else away. Each
  // stays until the user turns to something in the vault, which they do with it in front of them, or presses
  // Escape, which works also where the vault has nothing to turn to. Escape is pressed for much else as well, so
  // it leaves a line that somebody has to see: one that stays. A thing has one line: what is said of it last
  // takes the place of what was said before. A line that is not true any more goes before that: when its thing is
  // deleted here, when a later list says otherwise, and when Go says what has become of the thing. The lines of
  // several things are not joined into one sentence: each changes or goes by itself, and a joined one would be
  // partly true in between. A vault whose tab was closed with something in doubt says so again when it is opened,
  // since it is read then. Nobody knows for how long the tab was closed, so the list that it reads tells what the
  // vault has, and not whose that is.
  const [lines, setLines] = useState<Line[]>(() => doubts.map(unsure));
  useEffect(() => {
    if (doubts.some((d) => d.until)) doubting((old) => old.map((d) => ({ ...d, until: 0 })));
  }, []);
  const tell = (these: Line[]) => setLines((old) => [...old.filter((t) => !these.some((now) => thing(now) === thing(t))), ...these]);
  // All three can come while another vault is in view, minutes after what they are about was asked for. Nobody sees
  // them there, so the tab of the vault is marked until the user looks. Only what is said anew counts for that: not
  // a line that goes, nor one that a reading of the vault leaves as it was.
  const voiced = [news, word, ...lines].flatMap((it) => it?.text ?? []);
  const heard = useRef(voiced); // what it said the last time
  useEffect(() => {
    if (!active && voiced.some((text) => !heard.current.includes(text))) missed();
    heard.current = voiced;
  }, [voiced.join("\n")]);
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
  const latest = useRef(lists); // the lists as they are, for the same
  latest.current = lists;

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
  // theirs is for what the user selects, with the vault in front of them, and not for what the window selects for them.
  // escaped is for Escape, which turns away from everything. It is pressed to close a dialog or a menu as well, and
  // once more when nothing seems to happen. So it leaves what says that a change may have been made, is still being
  // made, or that nobody can tell what has come of it.
  const select = (id: string, all = none, theirs = true, escaped = false) => {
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
    setNews((old) => (escaped && old?.stays ? old : null));
    if (theirs) setLines((old) => (escaped ? old.filter((t) => t.stays) : []));
  };
  // The details of an item say what went wrong with a change of it. Whoever has turned to something else by then
  // hears it from the vault. unclear and refused end the sentence about what may have happened, and about what has not.
  // What is not there any more leaves the list with the next reading, and its details with it, so the vault says that to everybody.
  // A line that says that the vault has the thing is over with that word of Go's, whether a list can be read after it or not.
  const apart = (of: Pick<Item, "kind" | "name">, { reason }: Problem, unclear: string, refused: string) => {
    if (reason === Reason.NotFound) setLines((old) => old.filter((t) => !t.has || thing(t) !== thing(of)));
    if (shows(of) && reason !== Reason.NotFound) return;
    const text =
      reason === Reason.Unsure
        ? `It is not clear whether ${called(of)} ${unclear} Its details say more.`
        : reason === Reason.NotFound
          ? `${called(of, "The")} is not there any more. Somebody may have deleted it.`
          : `${called(of, "The")} ${refused}. Its details say why.`;
    setNews({ text, wrong: true, stays: reason === Reason.Unsure });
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
  // vault can open in parts, because each role starts to work by itself. Until
  // then its lists are checked every ten seconds. Nothing else is read again
  // for that, and what the window shows stays until Azure answers otherwise.
  // The change is for some kinds of what is in the vault, and nobody waits for
  // the others: a role that reads secrets never opens the keys. Each kind
  // waits for the change that was made for it last, so a role for the keys
  // does not end the wait for a role that opens the secrets.
  const [waits, setWaits] = useState<Partial<Record<Kind, Wait>>>({});
  const waitFor = (wait: Wait, of: Kind[]) => setWaits((old) => ({ ...old, ...Object.fromEntries(of.map((k) => [k, wait])) }));
  const awaited = kinds.filter((k) => Date.now() < (waits[k]?.until ?? 0));
  // A look that Azure has not answered says nothing about the change, so the wait goes on through it.
  const late = (k: Kind) => {
    const { problem, busy, items } = lists[k];
    return awaited.includes(k) && (problem ? problem.reason === waits[k]!.reason || unanswered(problem) : busy && !items.length);
  };
  const waiting = kinds.some(late);
  const reading = kinds.some((k) => lists[k].busy || lists[k].checking);
  // What has opened is said of the kinds that were looked at for it. Another change, for other kinds, does not
  // make it a word about those.
  const [opened, setOpened] = useState<Kind[] | null>(null);
  const withheld = useRef<Partial<Record<Kind, Wait>>>({}); // the wait of each kind during which the vault has kept that kind back
  useEffect(() => {
    if (reading) return;
    for (const k of kinds) if (lists[k].problem) withheld.current[k] = waits[k];
    const open = awaited.filter((k) => !lists[k].problem && !(waits[k]!.quiet && withheld.current[k] !== waits[k]));
    setOpened((old) => (waiting || !open.length ? null : old?.join() === open.join() ? old : open));
    if (!waiting) return;
    const timer = setTimeout(() => check(awaited), pause);
    return () => clearTimeout(timer);
  }, [waits, waiting, reading]);

  const wanted = kind ? [kind] : kinds;
  const busy = wanted.some((k) => lists[k].busy);
  const missing = wanted.filter(late);
  // Kinds that wait for different changes have more than one thing said about them.
  const each = (says: (wait: Wait) => string | undefined) => [...new Set(missing.flatMap((k) => says(waits[k]!) ?? []))];
  const shut = missing.length === wanted.length;
  // Go's words about a role that is active are also said where the window does not wait for what the role opens:
  // the vault keeps that back for another reason then, and nothing else would say that the role is active.
  const stuck = awaited.filter((k) => lists[k].problem && !late(k));
  const words = [...new Set(stuck.flatMap((k) => waits[k]!.says ?? []))].filter((says) => !each((wait) => wait.says).includes(says));
  // Nor are they said again as news where a wait says them.
  const said = [...each((wait) => wait.says), ...words];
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

  /** reads is for a role that reads values and that the user has got just now. Azure takes a while to act on it, and what it has refused before says nothing about now. */
  const reads = () => {
    delay(Date.now() + patience);
    if (app.uncopied?.vault === name) app.forget();
  };
  const [allowing, setAllowing] = useState(false);
  const allow = (label: string, reason: Reason, change: (vault: string) => CancellablePromise<boolean>, address = "") => ({
    label: allowing ? "Asking Azure…" : label,
    run: () => {
      if (allowing) return;
      setAllowing(true);
      const done = (yes?: boolean) => {
        setAllowing(false);
        if (!yes) return;
        waitFor({ reason, until: Date.now() + patience }, kinds);
        if (reason === Reason.NoRole) reads(); // the roles that Go gives read the values as well
        refresh();
      };
      change(name).then(done, (e) => {
        done();
        const why = tried(e);
        // Go names the address after no clear answer to a rule of a firewall, and the window does not call it safe
        // to try again then. What ends without a word of Go's names none, so the one that the vault refused stands for it.
        app.fail(why.reason === Reason.Unsure ? { ...why, address: why.address || address } : why);
        if (why.reason === Reason.Unsure) refresh(); // only the vault knows whether it worked
      });
    },
  });
  // Where access policies keep the user out, they can tick what their own is to allow. That starts with reading
  // what the vault refuses in view, or with what it takes to read a thing or to change it, where the policies did
  // not allow that. Go decides whether the vault is one that a policy helps with: this only offers.
  // The dialog for it stays until the user closes it or Go says that the policy allows what is ticked, also where
  // the vault opens meanwhile, as it can after a sign-in from the dialog. The one for a role goes then, because it
  // only offers what opens the vault in view. This one is for writing and deleting as well, which no list shows,
  // and what is ticked in it is the user's: it would be lost with the dialog.
  const [granting, grant] = useState<Want[] | null>(null); // what the dialog for an access policy begins with
  const [allowed, setAllowed] = useState(0); // how often Go has said that the user's access policy allows what was ticked
  // Only a vault that Azure lists can be changed.
  const fix = !vault
    ? undefined
    : refused && refused.reason === Reason.NoRole
      ? allow("Give yourself access", Reason.NoRole, service.GrantAccess)
      : refused && refused.reason === Reason.NoPolicy
        ? { label: "Give yourself an access policy…", run: () => grant(wanted.map((kind) => ({ kind, level: Level.Read }))) }
        : refused && refused.reason === Reason.Firewall && refused.public
          ? allow("Let this address through", Reason.Firewall, service.AllowAddress, refused.address)
          : undefined;
  // A policy that has changed takes Azure a moment as well, and Go has said so in its own words. One that allows
  // already what was ticked can take that moment too, where the vault refuses it all the same: it was changed
  // just before then, as by a change that got no clear answer. So the vault does the same for both. The wait is
  // for the kinds that the user has ticked reading for and that the vault does not list: the policy opens nothing
  // else. Which those are is decided when Go answers. That can be long after the press, and the vault may keep
  // back by then what it was still reading. Whatever it keeps back counts, for any reason: a read that Azure did
  // not answer says nothing about the policy. What is still being read when Go answers is waited for as for a
  // role: nobody hears that it has opened, unless the vault keeps it back first. Where the vault lists all that
  // was ticked, no list can tell whether it goes by the policy yet, so the vault only says Go's words, as news.
  const granted = (says: string, wants: Want[]) => {
    grant(null);
    // What the details say that the vault has refused for lack of a permission was about the policy as it was. It
    // goes with the dialog, as the refusal of a value goes with the role for it, and the details read again what
    // they read by themselves, which is never a value. The button that the dialog gives the keyboard back to goes
    // as well, so the keyboard goes where it goes for a role.
    const old = <T extends { problem?: Problem }>(was: T | null) => (was?.problem?.reason === Reason.NoPolicy ? null : was);
    setRemoval(old);
    setRestoring(old);
    setRenewing(old);
    setAllowed((n) => n + 1);
    park((n) => n + 1);
    const now = latest.current;
    const reads = kinds.filter((k) => wants.some((w) => w.kind === k && w.level === Level.Read));
    const kept = reads.filter((k) => now[k].problem);
    const wait = { reason: Reason.NoPolicy, until: Date.now() + patience, says };
    waitFor(wait, kept);
    waitFor({ ...wait, quiet: true }, reads.filter((k) => !now[k].problem && now[k].busy));
    if (!kept.length) return setNews({ text: says, until: wait.until });
    refresh();
  };
  // Such news says what the vault may take a moment for. It is old once the vault has been read again, as it is
  // for a newer change that the vault waits for, and when the time is over that the vault would have waited.
  useEffect(() => setNews((old) => (old?.until ? null : old)), [again]);
  useEffect(() => {
    if (!news?.until) return;
    const timer = setTimeout(() => setNews((old) => (old === news ? null : old)), news.until - Date.now());
    return () => clearTimeout(timer);
  }, [news]);
  // Where a company gives its roles for a time, the user may have one to activate. Go is asked once each time that
  // the vault is read and refuses what is in view for lack of a role. What it has found counts for that read only,
  // and for all of it: whoever turns to a kind that is open and back does not have Go asked again.
  const lacking = !!refused && refused.reason === Reason.NoRole;
  const [looked, setLooked] = useState(""); // the read that Go was asked for
  // A vault that lists its secrets can refuse their values for lack of a role: one such as Key Vault Reader shows
  // names only. Where the details say that of a value that the user has asked for, Go is asked as well, once for
  // each read of the vault. The value itself is never asked for again but by the user.
  const [unread, setUnread] = useState(0); // when the vault has refused the value that the details say so of
  // The bar with the clipboard says the same of a copy, and gets what the vault has to offer for it while this
  // vault is in view: the dialog of a vault says what has become of a role where that vault is.
  const uncopied = active && app.uncopied?.vault === name ? app.uncopied.at : 0;
  // A role that reads values takes Azure a while too. A value that is refused until then is refused for that, as
  // far as anybody knows, so nobody looks for another role. After ten minutes a refusal is one as any other. The
  // workspace knows until when: the role is the user's, whatever becomes of this tab meanwhile.
  const [activating, activate] = useState<"" | "choosing" | "sent">("");
  // The dialog is for what the vault refuses in view, or for the values alone, where a refusal of one has offered it.
  const [reader, wantReader] = useState(false);
  const eligible = useLoad(vault && (lacking || [unread, uncopied].some((at) => at > 0 && at >= due) || (reader && activating) || looked === again) ? again : "", () => {
    setLooked(again);
    return service.EligibleRoles(name);
  });
  // The dialog for it stays while the vault is read again, and afterwards if the vault refuses as before. It goes
  // when the vault has opened or refuses for another reason: there is nothing to activate a role for then. Once the
  // user has sent a request, it stays whatever becomes of the vault, until they close it: nobody else would say what
  // Azure has made of the request. If they say no to Go's question, nothing was sent, and it goes as before. The
  // dialog for the values stays until the user closes it: nothing asks for the value again, so nothing says that
  // it is not refused any more.
  useEffect(() => {
    if (activating === "choosing" && !reader && !busy && !lacking) activate("");
  }, [activating, reader, busy, lacking]);
  // Go says of each role which kinds it opens. Only those are offered that open something of what is refused in
  // view: any other one would be activated for nothing that the user looks at.
  const opening = (eligible.value?.roles ?? []).filter((r) => r.reads?.some((k) => wanted.includes(k)));
  // What the dialog offers is what Go has found for the vault as it was read last. While what is in view is read
  // again, nobody knows what that will be. A kind that waits for Azure is not read for that: nobody looks for a
  // role for it until Azure has answered.
  const rereading = wanted.some((k) => lists[k].busy && !late(k));
  // For the values, only a role counts of which Go says that it reads them. Go finds the roles while the dialog
  // for them is open, also for a vault that is read again meanwhile.
  const readers = (eligible.value?.roles ?? []).filter((r) => r.values && r.reads?.includes(Kind.Secret));
  const roles: Loaded<Eligibility> =
    vault && (reader || lacking)
      ? { ...eligible, value: eligible.value && { ...eligible.value, roles: reader ? readers : opening } }
      : { busy: rereading, value: rereading ? undefined : noRoles, reload: eligible.reload };
  // Only Go knows that there is no role, and it is asked where a vault that Azure lists refuses for lack of one.
  // For a vault that Azure does not list, it would find none. Elsewhere nobody has looked, and the dialog says why.
  const unasked =
    vault === undefined
      ? "Strongroom could not read your list of vaults, so it has not looked for roles again."
      : reader || lacking
        ? undefined
        : missing.length
          ? `Strongroom is waiting for Azure to let you into ${name}, and has not looked for roles again.`
          : `${name} does not keep you out for lack of a role now, so Strongroom has not looked for roles again.`;
  // The offer says what the role opens that opens the most of it. A role that lists the secrets and does not read
  // their values shows their names, and the offer does not promise more. Of two that open as much, it is for the
  // one that reads the values.
  const most = opening
    .map((r) => {
      const opens = wanted.filter((k) => r.reads!.includes(k));
      return { opens, whole: r.values || !opens.includes(Kind.Secret) };
    })
    .reduce((a, b) => (b.opens.length > a.opens.length || (b.opens.length === a.opens.length && b.whole && !a.whole) ? b : a), { opens: [] as Kind[], whole: false });
  const all = most.opens.length === kinds.length;
  const first = opening.length
    ? {
        label: "Activate a role…",
        text: `You can activate a role that ${most.whole ? `opens ${all ? "this vault" : `its ${named(most.opens)}`}` : `shows the names ${all ? "in this vault" : `of its ${named(most.opens)}`}`} for a time.`,
        run: () => {
          wantReader(false);
          activate("choosing");
        },
      }
    : undefined;
  /** has is what the vault has for a value that it has refused at a time for lack of a role. */
  const has = (at: number): Closed | undefined =>
    at < due
      ? { says: soon }
      : readers.length
        ? {
            first: {
              label: "Activate a role…",
              text: `You can activate a role that reads the values of secrets in ${name} for a time.`,
              run: () => {
                wantReader(true);
                activate("choosing");
              },
            },
          }
        : undefined;
  // The bar is drawn outside the vaults, so it is told what the vault has to offer, and when that is over. That a
  // role is on its way is not for the vault to say there: the workspace does, wherever the user looks.
  const forCopy = uncopied && uncopied >= due ? has(uncopied) : undefined;
  const offers = !!forCopy;
  useEffect(() => {
    if (!forCopy) return;
    app.explain(name, forCopy);
    return () => app.explain(name);
  }, [offers]);
  // The dialog gives the keyboard back to the button that has offered the role, and that button goes with the
  // refusal of the value. The keyboard would go on to what is next to it, which copies and shows the value, and
  // nobody has pressed a key for that: Enter may still be down from the request, or come down once more for it.
  // So the keyboard goes to a button that stays, and that reads no value. That is before anything else happens,
  // so no key gets to the buttons of the value in between.
  const [parked, park] = useState(0); // how often the keyboard was taken there
  useLayoutEffect(() => {
    if (parked) reload.current?.focus();
  }, [parked]);
  // A role that is active takes Azure a while as well, and Go has said so in its own words. The wait is for what
  // that role opens. Without Go's words, only the vault knows whether a role is active.
  const activated = (says?: string, opens: Kind[] = [], values = false) => {
    activate("");
    if (says) {
      const wait = { reason: Reason.NoRole, until: Date.now() + patience, says };
      // All that the role opens is waited for, also what the vault did not keep back when the request was sent.
      // Where the dialog was for the values, that is the secrets: the vault listed them, as far as anybody knew,
      // and it can refuse them by now, because a role that the user had before may have ended. Nobody hears
      // that such a kind has opened, unless the vault keeps it back first.
      const listed = opens.filter((k) => !lists[k].problem);
      waitFor(wait, opens.filter((k) => !listed.includes(k)));
      waitFor({ ...wait, quiet: true }, listed);
    }
    if (values) {
      reads();
      park((n) => n + 1);
    }
    // No value comes by itself, however long anybody waits: a value only goes to the window when the user asks
    // for it. So the window says what is left to do.
    if (says && reader) setNews({ text: `${says} Show or copy the value again then. Strongroom does not read it by itself.` });
    refresh();
  };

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
    select(`${of}/${name}`, none, false);
  };
  const save = (secret?: Item) => {
    const { item, edit, older } = writing!;
    setSaved(secret);
    if (secret) moved(secret);
    changed(older ? undefined : secret);
    if (item) keep([...kept, id(item)]);
    if (secret && item && !edit) {
      setMade(secret.version);
      turned();
    }
    if (!secret || item) return;
    present(secret.name);
  };
  const forged = (made: Item, says = outcome({ kind: made.kind, name: made.name, had: false, sent: true, item: made })) => {
    changed(made);
    present(made.name, made.kind);
    setNews({ text: says, has: made });
    moved(made);
    setLines((old) => old.filter((t) => thing(t) !== thing(made))); // what was said of it before is over
  };
  // Azure may have made a key or a certificate if there was no clear answer to it, or if somebody gave up while Go
  // asked. Only the vault can tell: its list of that kind, whole, from a reading that was asked for afterwards. Until
  // that is there, the thing stays in doubt, also when its dialog is closed, and no dialog asks for one of its kind
  // and name. Then the vault says what has come of it: whoever has closed the dialog is at something else by now,
  // and stays there. A key does not wait for the list of certificates, nor a certificate for the keys, and what the
  // vault has said of the one stays when it says what has come of the other. Azure may be at it whether this tab is
  // open or not, so the workspace keeps what is in doubt: a tab that is opened again waits for its list as well.
  const [came, setCame] = useState<Came[]>([]); // what the last such reading has said about each
  // A thing that the list has after the reading is not the one that was made if the vault had it before. The list
  // tells that when a try begins, if it is whole: one that is still on its way, or that could not be read, can only
  // tell that the vault has the thing. A whole one can be old, so it does not tell that the name was free.
  // The key and the secret that Azure keeps for a certificate are the certificate's, under its name, and the list
  // shows neither beside it. Such a key is not the key of that name that somebody has asked for. Where the list
  // shows it as a key, because the certificates cannot be read, nobody can tell whose it is, and it is a key of
  // that name: what the vault says of a name is what its list shows.
  const entry = ({ kind, name: called }: Pick<Item, "kind" | "name">) => everything.find((i) => i.kind === kind && i.name.toLowerCase() === called.toLowerCase());
  const holds = (of: Doubt) => !!entry(of) || (lists[of.kind].whole ? false : undefined);
  const doubt = (of: Doubt) => {
    doubting((old) => [...old, of]);
    tell([unsure(of)]);
    refresh(); // which names a new reading, so the list that is there is not taken for it
  };
  // The list that tells whose a thing is comes soon after the try: the first reading after it, by this computer's
  // clock. What keeps an answer away often keeps the list away as well, and nobody knows for how long. So a reading
  // that fails ends the time in which a list can tell, and a later one only tells what the vault has.
  useEffect(() => {
    const missed = doubts.filter((d) => d.until && unlisted(d.kind));
    if (missed.length) doubting((old) => old.map((d) => (missed.includes(d) ? { ...d, until: 0 } : d)));
    const told = doubts.filter((d) => known(d.kind));
    if (!told.length) return;
    const now = told.map((d) => ({ ...d, item: entry(d), late: Date.now() > (d.until ?? 0) }));
    doubting((old) => old.filter((d) => !told.includes(d)));
    setCame(now);
    tell(now.map((c) => ({ kind: c.kind, name: c.name, text: outcome(c), wrong: !ours(c), has: !!c.item, stays: unsettled(c) })));
  }, [again, lists[Kind.Key], lists[Kind.Certificate]]);
  // A line that says that a thing is not there tells the user to look again, and Azure lists a certificate when it
  // has made it. Once a whole list from a later reading has the thing, the line is not true any more. The vault says
  // then that it lists the thing, which is so whatever Azure lists of what it is still making. Nothing is opened for it.
  // A line that says that the vault has a thing is not true any more once such a list is without it: somebody has
  // deleted the thing, or Azure has given up making it. That line goes, and the list shows what is there. So does
  // the news that a thing was made, which says the same where a dialog had the name of the thing.
  useEffect(() => {
    setNews((old) => (old?.has && known(old.has.kind) && !entry(old.has) ? null : old));
    setLines((old) =>
      old.flatMap((line) => {
        if (line.has === undefined || !known(line.kind)) return line;
        const now = entry(line);
        if (line.has) return now ? line : [];
        return now ? { kind: now.kind, name: now.name, text: `The vault lists ${called(now)} now.`, has: true } : line;
      }),
    );
  }, [again, lists[Kind.Key], lists[Kind.Certificate]]);
  // Azure has taken the request for a certificate, and Go has stopped looking before it knew what has become of
  // it. Go's words say to look again in a while. The vault is read once, for a certificate that is there by now,
  // and nobody looks again and again for the user.
  const begun = (name: string, says: string) => {
    tell([{ kind: Kind.Certificate, name, text: says, wrong: true, has: false, stays: true }]);
    refresh();
  };
  // Go has said clearly since what has become of a thing: that Azure has not made it, or that its name is taken.
  // That is the last word about it, so what the vault has said of it before is over. A list that does not have
  // what Go says the vault has is behind, and is read again. The name can be that of a certificate's key, which
  // the list of keys has: it is not behind then, however often Go says so.
  const over = (of: Doubt, listed = false) => {
    setLines((old) => old.filter((t) => thing(t) !== thing(of)));
    if (listed && !lists[of.kind].items.some((i) => i.name.toLowerCase() === of.name.toLowerCase())) refresh();
  };
  /** unlisted is why the list of a kind could not be read since something of that kind came into doubt, if it could not. */
  const unlisted = (kind: Kind) => (doubts.some((d) => d.kind === kind) && lists[kind].read === again ? lists[kind].problem : undefined);
  // A key and a certificate say what they are: a secret can have their name.
  const deleted = ({ kind, name: thing }: Item) => {
    setRemoval(null);
    setNews({ text: `${called({ kind, name: thing }, "The")} was deleted${kind === Kind.Certificate ? ", with its key and its secret" : ""}. For a while it can be brought back.`, bin: [id({ kind, name: thing }).toLowerCase()] });
    removed([thing], kind);
    moved({ kind, name: thing });
    setLines((old) => old.filter((t) => t.kind !== kind || t.name.toLowerCase() !== thing.toLowerCase())); // what was said of it is not true of a thing that is gone
    // It is not missing. The address of a certificate's key or secret has led to the certificate.
    seek((old) => (old && (old.kind === kind || kind === Kind.Certificate) && old.name.toLowerCase() === thing.toLowerCase() ? null : old));
  };
  // A deletion without a clear answer may have worked. Only the vault can tell: once the list of that kind is there
  // without the thing, it was deleted. Its row goes then, and with it the details that have said that nobody knows.
  const maybe = removal?.problem?.reason === Reason.Unsure ? removal.item : undefined;
  const its = maybe && lists[maybe.kind];
  useEffect(() => {
    if (maybe && known(maybe.kind) && !its!.items.some((i) => i.name.toLowerCase() === maybe.name.toLowerCase())) deleted(maybe);
  }, [its, again]);
  // News of a deletion says that the thing can be brought back. That is over as well once a whole list shows the
  // thing again: somebody has brought it back. Azure can list a deleted thing for a moment, so the reading that
  // the deletion itself has asked for does not count. The news is said together with that reading being asked for.
  const early = useRef<[typeof news, string]>([null, again]); // the news, and the reading that was asked for when it was said
  useEffect(() => {
    if (early.current[0] !== news) early.current = [news, again];
    if (news?.bin && again !== early.current[1] && everything.some((i) => known(i.kind) && news.bin!.includes(thing(i)))) setNews(null);
  }, [news, again, lists[Kind.Secret], lists[Kind.Key], lists[Kind.Certificate]]);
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
        if (how === "delete") for (const secret of done.done ?? []) moved({ kind: Kind.Secret, name: secret });
        if (!complete(done)) return setChanging({ how, names, done });
        setChanging(null);
        setNews({ text: told(how, done.done!) + (how === "delete" ? ` For a while ${done.done!.length === 1 ? "it" : "they"} can be brought back.` : ""), bin: how === "delete" ? done.done!.map((secret) => thing({ kind: Kind.Secret, name: secret })) : undefined });
      },
      (e) => {
        setChanging(null);
        unsay.current = app.fail(tried(e));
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
      const problem = tried(e);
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
    if (!of || !thing) return;
    out(of, thing);
    // Whoever has closed the deleted items is at something else by now, and stays there. Those tell in their own line that it is back.
    if (!looking) return;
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
  // Where Go has no list with the vault, it waits for Azure's before it opens the portal or a terminal, which can
  // take minutes. The button of each is marked meanwhile.
  const calls = { portal: useCalls(), terminal: useCalls() };
  // The page names the vault and nothing else. Go says which variables the terminal has.
  // In the demo it opens none, because the vaults are made up, and says which ones a terminal would have.
  const terminal = () => {
    setNews(null);
    calls.terminal.during(service.OpenTerminal(name)).then((names) => {
      const set = (names ?? []).join(", ").replace(/, (\w+)$/, " and $1");
      setNews({ text: app.settings.demo ? `The demo opens no terminal. One would have ${set} set.` : `A terminal opens for ${name}. It has ${set} set.` });
    }, app.fail);
  };
  useKeys(
    active
      ? {
          "mod+n": create,
          "mod+f": () => enter(search.current),
          "mod+r": refresh,
          f5: refresh,
          "mod+t": (e) => e.repeat || terminal(), // one press is one terminal, however long it lasts
          // A press that is held, or that comes as a dialog goes, was not meant for the vault.
          escape: (e) => e.repeat || lately(app.gone) || (selected || sought || several || lines.some((t) => !t.stays) ? select("", none, true, true) : setQuery("")),
        }
      : {},
  );
  const beside = useDragged((width: number) => service.SetPaneWidth("details", width));
  const sized = beside.dragged ?? app.settings.paneWidths?.details ?? 0; // the details, if the user has
  const usual = Math.round(Math.max(sizes.details[0], Math.min(room * 0.34, 420))); // as in the style sheet
  // The list keeps its room. A window that is too small for what was chosen wins over that.
  const widest = Math.max(sizes.details[0], Math.min(sizes.details[1], Math.floor(room * 0.6), room - sizes.list));
  const width = Math.min(sized || usual, widest);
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
          {!nothing && (
            <NewMenu
              entries={[
                { label: "New key…", run: () => forge("key") },
                { label: "New certificate…", run: () => forge("certificate") },
                { label: "Import certificate…", run: () => forge("file") },
              ]}
            />
          )}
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
            <button className="quiet" aria-label="Open in the Azure portal" title="Open in the Azure portal" aria-busy={calls.portal.busy} onClick={() => void calls.portal.during(service.OpenPortal(name, Kind.$zero, "")).then(null, app.fail)}>
              <Icon.Outside />
            </button>
          )}
          <button className="quiet" aria-label="Open a terminal for this vault" title={`Open a terminal for this vault (${shortcut("mod", "T")})`} aria-busy={calls.terminal.busy} onClick={terminal}>
            <Icon.Terminal />
          </button>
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
          {shut && (
            <p className="unseen">
              {each((wait) => wait.says).map((says) => `${says} `)}
              Waiting for Azure to let you in
            </p>
          )}
          {opened && <p className="unseen">{opened.length < kinds.length ? `${listed(opened)} are` : `${name} is`} open now</p>}
          {saved && (
            <p key={saved.updated} className="unseen">
              {saved.name} was saved
            </p>
          )}
          {news && !said.includes(news.text) && (
            <p className={news.wrong ? "partly" : "partly done"}>
              {news.wrong && <Icon.Warning />}
              <span>{news.text}</span>
              {news.bin && <button onClick={() => look(true)}>Deleted items</button>}
            </p>
          )}
          {lines.map((t) => (
            <p key={`${thing(t)} ${t.text}`} className={t.wrong ? "partly" : "partly done"}>
              {t.wrong && <Icon.Warning />}
              <span>{t.text}</span>
            </p>
          ))}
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
          {words.map((says) => (
            <p key={says} className="partly done">
              <span>{says}</span>
            </p>
          ))}
          {missing.length > 0 && !shut && (
            <p className="partly">
              <Icon.Warning />
              <span>
                {each((wait) => wait.says).map((says) => `${says} `)}
                {listed(missing)} are still missing. They come by themselves, as soon as Azure lets you see them.
              </span>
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
              {each(promised).join(" ")} {awaited.length < kinds.length ? `The ${named(missing)} open here by themselves.` : "The vault opens here by itself."}
            </p>
          </div>
        ) : refused ? (
          <div className="refused">
            <Trouble problem={refused} vault={name} role={roleFor(kind)} fix={fix} first={first} retry={refresh} />
          </div>
        ) : (
          <div className="listed">
            <div className="contents" style={sized ? ({ "--details": `${width}px` } as CSSProperties) : undefined}>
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
              {active && item && <Edge label="Width of the details" value={width} min={sizes.details[0]} max={widest} left follow={beside.follow} keep={beside.keep} />}
              {active && item && <Details key={`${selected} ${sought?.visit ?? ""}`} version={sought?.version} turned={turned} vault={name} item={item} again={again} looks={looks(item.kind)} made={made} write={write} copy={() => copy({ names: [item.name], one: true })} remove={() => remove(item)} removal={removal && id(removal.item) === id(item) ? removal : undefined} restore={(v) => restore(item.name, v)} restoring={restoring?.name === item.name ? restoring : undefined} renew={() => renew(item.name)} renewing={item.kind === Kind.Key && renewing?.name === item.name ? renewing : undefined} seen={item.kind === Kind.Key && unseen.includes(item.name) ? () => setUnseen((old) => old.filter((k) => k !== item.name)) : undefined} held={held} allow={vault ? (kind, level) => grant([...new Set([Level.Read, level])].map((level) => ({ kind, level }))) : undefined} menu={menu?.of === selected ? { at: menu.at, close: () => setMenu(null) } : undefined} closed={unread ? has(unread) : undefined} unread={setUnread} due={due} allowed={allowed} close={() => select("")} />}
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
        <DeletedDialog vault={name} shown={active && looking} back={back} gone={out} tell={(text, wrong, of) => say(text ? { text, wrong, of: of && thing(of) } : null)} close={() => look(false)} />
        {active && guarded && <ProtectionDialog vault={name} close={() => guard(false)} />}
        {active && writing && <SecretDialog vault={name} {...writing} saved={save} many={many} close={() => write(null)} />}
        {active && forging === "key" && <KeyDialog vault={name} doubts={doubts} unread={unlisted(Kind.Key)} came={came} doubt={doubt} has={holds} over={over} made={forged} refresh={refresh} close={() => forge("")} />}
        {active && forging === "file" && <CertificateFileDialog vault={name} doubts={doubts} unread={unlisted(Kind.Certificate)} came={came} doubt={doubt} has={holds} over={over} made={forged} refresh={refresh} close={() => forge("")} />}
        {active && forging === "certificate" && <CertificateDialog vault={name} doubts={doubts} unread={unlisted(Kind.Certificate)} came={came} doubt={doubt} has={holds} over={over} made={forged} begun={begun} refresh={refresh} close={() => forge("")} />}
      </section>
      {/* While Go creates secrets, only these two can stop it and say what it has done. They are not in what is hidden with the tab, so they stay whatever becomes of that. The workspace keeps a vault that opens late from taking over meanwhile. */}
      {importing && <ImportDialog vault={name} changed={refresh} close={() => setImporting(false)} />}
      {copying && <CopyDialog vault={name} {...copying} vaults={vaults} changed={copied} close={() => copy(null)} />}
      {/* Nor is this one, while Go deletes several secrets or switches them, and while it says what has come of them. */}
      {changing && <ChangeDialog vault={name} {...changing} close={() => setChanging(null)} />}
      {/* Nor is this one, which can have a copy on its way too, and values that somebody has agreed to have read. */}
      {comparing && <CompareDialog vault={name} vaults={vaults} changed={copied} close={() => compare(false)} />}
      {/* Nor this one, which waits for what Azure makes of a request. */}
      {activating && <ActivateDialog vault={name} found={roles} secrets={wanted.includes(Kind.Secret)} values={reader} unasked={unasked} hold={(on) => activate(on ? "sent" : "choosing")} active={activated} close={() => activate("")} />}
      {/* Nor this one, which waits for Go's question and for what Azure makes of the change. */}
      {granting && <PolicyDialog vault={name} ticked={granting} changed={granted} kept={kinds.filter((k) => lists[k].problem)} refresh={refresh} close={() => grant(null)} />}
    </>
  );
}
