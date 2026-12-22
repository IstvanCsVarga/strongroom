import { useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { CancellablePromise } from "@wailsio/runtime";
import { Kind, Level, problem, Reason, service, until, type Exported, type Item, type Problem } from "./api";
import { AppContext, noFiles } from "./context";
import { away, ends, moment, validity } from "./format";
import { shortcut, unheld, useKeys, useLoad, visible } from "./hooks";
import * as Icon from "./icons";
import { Menu, type At, type Entry } from "./Menu";
import type { Writing } from "./SecretDialog";
import { typed } from "./Sidebar";
import { roleFor, Trouble, type Action, type Closed } from "./Trouble";

const pause = 150; // before loading, for people who hold an arrow key down

type Props = {
  vault: string;
  item: Item;
  version?: string; // to open at first, in place of the current one
  turned: () => void; // the user has picked another one than that
  again: string; // what was loaded is out of date when this changes
  looks: number; // how often the vault was asked whether it answers otherwise by now, which what was loaded may do as well
  made: string; // the last version that the user has added to something
  write: (w: Writing) => void;
  /** copy is for another vault, or for another name. */
  copy: () => void;
  remove: () => void;
  removal?: Removal; // if it is about this item
  /** restore has an older version become the current one, and tells whether it is. */
  restore: (version: Item) => Promise<boolean>;
  restoring?: Restoring; // if it is about this item
  /** renew has a key get a new version like its current one, and tells whether it has. */
  renew: () => Promise<boolean>;
  renewing?: Renewing; // if it is about this item
  /** seen is there for a key that may have a version which nobody has seen, and is called once its versions have been read again. */
  seen?: () => void;
  /** held says why a deletion or a new version has to wait for something that Strongroom is doing for another item, if it has. */
  held?: { remove?: string; renew?: string };
  /** allow lets the user tick an access policy with that much of a kind, and reading of it. It is there for a vault that Strongroom can change. */
  allow?: (kind: Kind, level: Level) => void;
  menu?: { at: At; close: () => void }; // if the menu of this item was asked for, and where
  /** closed is what the vault has for the value that it has refused here for lack of a role. */
  closed?: Closed;
  /** unread tells the vault when it has refused a value so, and with 0 that the details do not say so any more. */
  unread: (at: number) => void;
  due: number; // changes when the user has got a role that reads values: what was refused before says nothing about now
  allowed: number; // changes when Go has said that the user's access policy allows what they ticked: nor does what was refused for lack of a permission
  close: () => void;
};

/** Removal is a deletion that the user has asked for, or what went wrong with one. */
export type Removal = { item: Item; problem?: Problem };

/** Restoring is an older version that is to become the current one, or what went wrong with that. */
export type Restoring = { name: string; version: string; problem?: Problem };

/** Renewing is a key that is to get a new version, or what went wrong with that. */
export type Renewing = { name: string; problem?: Problem };

/** Details is the panel about one item. Its value is hidden, and gone with it. */
export function Details({ vault, item, version: wanted = "", turned, again, looks, made, write, copy, remove, removal, restore, restoring, renew, renewing, seen, held, allow, menu, closed, unread, due, allowed, close }: Props) {
  const app = useContext(AppContext);
  // What a change lacks in the vault's access policies, the user may be able to give themselves. Go decides whether they can.
  const policy = (p: Problem, kind: Kind, level: Level) => (allow && p.reason === Reason.NoPolicy ? { label: "Give yourself an access policy…", run: () => allow(kind, level) } : undefined);
  // So it is with what the vault does not let them read of a thing that it lists: a policy can allow listing without getting.
  const reading = (p: Problem) => policy(p, item.kind, Level.Read);
  const versions = useRead("versions", () => service.Versions(vault, item.kind, item.name), { again, looks, allowed });
  const [chosen, choose] = useState<Item | null>(null); // a version, or null for the current one
  useEffect(() => choose(null), [made]);
  const all = versions.value ?? [];
  const [sought, seek] = useState(wanted);
  const [lost, lose] = useState(false); // whether there is no such version
  useEffect(() => {
    if (!sought || !versions.value) return;
    const found = all.find((v) => v.version === sought);
    choose(found ?? null);
    lose(!found);
    seek("");
  }, [sought, versions.value]);
  // The vault's list and that of the versions come at different times. Whichever
  // has heard of the latest change knows the current version, and that may be one
  // which the other does not have yet.
  const newer = (what: "created" | "updated") => Date.parse(item[what]!) > Date.parse(all[0]?.[what]!);
  const behind = newer("created");
  const current = all[0] && !behind && !newer("updated") ? all[0] : item;
  const shown = chosen ? (all.find((v) => v.version === chosen.version) ?? chosen) : current;
  const version = chosen?.version ?? "";
  const older = !!chosen && (all[0] ? behind || version !== all[0].version : Date.parse(chosen.created!) < Date.parse(item.created!));
  const limit = validity(shown);
  const place = { vault, kind: item.kind, name: item.name };
  // Azure itself looks after the secrets that belong to certificates.
  const own = item.kind === Kind.Secret && !item.managed;
  const asking = restoring && !restoring.problem;
  // Whoever has turned to another version meanwhile goes on looking at that one.
  const makeCurrent = (v: Item) => void restore(v).then((done) => done && choose((now) => (now?.version === v.version ? null : now)));
  const openPortal = () => void service.OpenPortal(vault, item.kind, item.name).then(null, app.fail);
  const copyAddress = () => app.copyAddress({ ...place, version });
  const edit = () => shown.version && write({ item: shown, edit: true, older });
  const newVersion = () => write({ item: current });
  // Azure makes the versions of a certificate's key. Any other key gets one like its current version: Go says what
  // that is like when it asks, so there is nothing to choose here.
  const ownKey = item.kind === Kind.Key && !item.managed;
  const making = renewing && !renewing.problem;
  // After no clear answer the key may have a version that the list here does not show. Until that list has been
  // read again, it gets no other one: Go could not tell that one from a version that was asked for twice.
  const toRead = !!seen && (versions.busy || !!versions.problem);
  useEffect(() => {
    if (seen && !toRead) seen();
  }, [!!seen, toRead]);
  // What keeps the key from a new version, where no button here says it: that, or a new version of another key.
  const noVersion = toRead ? "Its versions have to be read again first: it may have a new one already." : held?.renew;
  // An older version that is open makes way for the new one, unless the user has turned to another one meanwhile.
  const renewKey = () => waiting || noVersion || void renew().then((done) => done && choose((now) => (now?.version === version ? null : now)));
  const deleting = removal && !removal.problem;
  // One change of an item is on its way at a time: a key that is on its way out gets no version.
  const waiting = making || deleting;
  // A right click on the item offers what this panel does: the same functions, in
  // the same states. What is about the value comes from where the value is, once
  // that has said what it offers. The menu is drawn here all the same: the value
  // starts afresh when another version has become the current one, and a menu
  // that is open has to stay the one that it is, with the keyboard where it was.
  const [value, offer] = useState<Entry[]>();
  const first = item.kind === Kind.Secret ? value : [];
  const offered = menu && first && (
    <Menu
      label={item.name}
      at={menu.at}
      entries={[
        first,
        [
          { label: "Copy name", run: () => app.copyName(place) },
          { label: "Copy address", run: copyAddress },
        ],
        own
          ? [
              { label: "New version", run: newVersion },
              { label: "Edit", off: !shown.version, run: edit },
              { label: "Copy to a vault…", run: copy },
            ]
          : [],
        ownKey ? [{ label: making ? "Asking Azure…" : "New version", off: waiting || !!noVersion, why: noVersion, run: renewKey }] : [],
        [{ label: "Open in the Azure portal", run: openPortal }],
        // Azure looks after the key and the secret of a certificate, and deletes them with it.
        item.managed ? [] : [{ label: deleting ? "Asking Azure…" : `Delete ${item.kind}`, danger: true, off: waiting || !!held?.remove, why: held?.remove, run: remove }],
      ]}
      close={menu.close}
    />
  );
  // While the version of an address is looked for, the panel has next to nothing
  // to offer. A menu that waited for the rest would come when nobody asks for it.
  const early = !!sought && !!menu;
  useEffect(() => {
    if (early) menu?.close();
  }, [early]);

  const trouble = versions.problem && <Trouble problem={versions.problem} vault={vault} role={roleFor(item.kind)} fix={reading(versions.problem)} retry={versions.reload} />;
  const panel = (contents: ReactNode) => (
    // Go asks about what the buttons here change, and Return says no to its question. A key that is held down
    // presses again and again, so it would bring the question back each time, or ask for the next thing after a yes.
    <section className="details" aria-label={item.name} onKeyDown={(e) => e.key === "Enter" && e.repeat && e.preventDefault()}>
      <header>
        <Icon.KindIcon kind={item.kind} />
        <h2>{item.name}</h2>
        {/* The first button of the details, so the keyboard comes here when what had it in them goes away. A key that is still down then is not for the browser. */}
        <button className="quiet" aria-label="Open in the Azure portal" title="Open in the Azure portal" onKeyDown={unheld} onClick={openPortal}>
          <Icon.Outside />
        </button>
        <button className="quiet" aria-label="Close details" title="Close (Esc)" onClick={close}>
          <Icon.Close />
        </button>
      </header>
      {contents}
    </section>
  );
  // The current version in place of the one that was asked for could be copied unnoticed.
  if (sought) return panel(trouble ?? <p className="hint">Looking for the version in the address…</p>);

  return panel(
    <>
      {lost && <p className="state">The version in the address is not there. This is the current one.</p>}
      {(!shown.enabled || limit?.level) && (
        <p className="state" data-level={limit?.level}>
          {[!shown.enabled && "Disabled", limit?.level && limit.text].filter(Boolean).join(". ")}
        </p>
      )}
      {item.kind === Kind.Secret && (
        <Value key={`${app.session.connection} ${version || current.created}`} vault={vault} name={item.name} version={version} older={older} offer={offer} fix={reading} closed={closed} unread={unread} due={due} allowed={allowed} />
      )}
      {offered}
      {trouble}
      {own && (
        <div className="titled">
          <h3>Properties</h3>
          {/* Azure wants to know which version, and that is not known at once. */}
          <button aria-disabled={!shown.version} onClick={edit}>
            Edit
          </button>
        </div>
      )}
      <dl>
        <Fact name="Content type">{shown.contentType}</Fact>
        <Fact name="Expires">{moment(shown.expires)}</Fact>
        <Fact name="Valid from">{moment(shown.notBefore)}</Fact>
        <Fact name="Created">{moment(shown.created)}</Fact>
        <Fact name="Updated">{moment(shown.updated)}</Fact>
        <Fact name="Identifier" code>
          {/* A line may end after a slash, and so not in the middle of a word where the parts fit. */}
          {`https://${vault}.vault.azure.net/${item.kind}s/${item.name}${version && `/${version}`}`
            .match(/^https:\/\/[^/]*\/|[^/]+\/?/g)!
            .flatMap((part, i) => (i ? [<wbr key={i} />, part] : [part]))}
        </Fact>
      </dl>
      {/* Go makes the address by itself. The value has no part in it. */}
      <div className="buttons address">
        <button onClick={copyAddress}>Copy address</button>
        {!version && (
          <button aria-label="Copy address with version" aria-disabled={!shown.version} title={shown.version ? undefined : "The current version is not known yet"} onClick={() => shown.version && app.copyAddress({ ...place, version: shown.version })}>
            With version
          </button>
        )}
        {item.kind === Kind.Secret && (
          <button
            aria-label="Copy address as reference for an App Service"
            title={`What the settings of an App Service take in place of the value${version && ". With this version, the app stays with it"}`}
            onClick={() => app.copyAddress({ ...place, version, reference: true })}
          >
            As reference
          </button>
        )}
      </div>
      {Object.keys(shown.tags ?? {}).length > 0 && (
        <>
          <h3>Tags</h3>
          <dl>
            {Object.entries(shown.tags!).map(([name, value]) => (
              <Fact key={name} name={name} always>
                {value}
              </Fact>
            ))}
          </dl>
        </>
      )}
      {/* What was read of the version before is not about a new one, so it does not stay until that is read. */}
      {item.kind === Kind.Key && <KeyPart key={version || current.created} vault={vault} name={item.name} version={version} again={again} looks={looks} allowed={allowed} fix={reading} />}
      {item.kind === Kind.Certificate && <CertificatePart vault={vault} name={item.name} version={version} again={again} looks={looks} allowed={allowed} fix={reading} />}
      {(own || ownKey || all.length > 0) && (
        <>
          <div className="titled">
            <h3 id="versions">Versions</h3>
            {ownKey && (
              <button aria-disabled={waiting || !!noVersion} title={noVersion} onClick={renewKey}>
                {making ? "Asking Azure…" : "New version"}
              </button>
            )}
            {own && (
              <div className="buttons">
                {older && (
                  <button aria-disabled={asking} onClick={() => makeCurrent(chosen)}>
                    {asking ? "Asking Azure…" : "Make current"}
                  </button>
                )}
                <button onClick={newVersion}>New version</button>
              </div>
            )}
          </div>
          {restoring?.problem && restoring.version === version && <Trouble problem={restoring.problem} vault={vault} change="restore" name={item.name} fix={policy(restoring.problem, Kind.Secret, Level.Write)} />}
          {renewing?.problem && <Trouble problem={renewing.problem} vault={vault} change="renew" kind={Kind.Key} name={item.name} fix={policy(renewing.problem, Kind.Key, Level.Write)} />}
          {all.length > 0 && (
            <div className="versions" role="group" aria-labelledby="versions">
              {all.map((v, i) => {
                const newest = i === 0 && !behind;
                return (
                  <button
                    key={v.version}
                    aria-pressed={chosen ? version === v.version : newest}
                    onClick={() => {
                      turned();
                      choose(v);
                    }}
                    title={v.version}
                  >
                    <span>{moment(v.created)}</span>
                    <small>{[newest ? "Current" : away(v.created), !v.enabled && "disabled"].filter(Boolean).join(", ")}</small>
                  </button>
                );
              })}
            </div>
          )}
        </>
      )}
      {item.managed ? (
        <p className="hint">{`This ${item.kind} belongs to the certificate ${item.name}. Azure looks after it.`}</p>
      ) : (
        <div className="buttons whole">
          {own && <button onClick={copy}>Copy to a vault…</button>}
          <button className="delete" aria-disabled={waiting || !!held?.remove} title={held?.remove} onClick={() => waiting || remove()}>
            {deleting ? "Asking Azure…" : `Delete ${item.kind}`}
          </button>
        </div>
      )}
      {removal?.problem && <Trouble problem={removal.problem} vault={vault} change="delete" kind={item.kind} name={item.name} fix={policy(removal.problem, item.kind, Level.Delete)} />}
    </>,
  );
}

/** Fact is a line of a list, left out if there is nothing to say, or always there. */
function Fact({ name, code, always, children }: { name: string; code?: boolean; always?: boolean; children: ReactNode }) {
  if (!children && !always) return null;
  return (
    <div>
      <dt>
        <bdi>{name}</bdi>
      </dt>
      <dd>{code ? <code>{children}</code> : <bdi>{children}</bdi>}</dd>
    </div>
  );
}

/** selectedIn returns what is selected of an element's text. The selection can start and end outside of it. */
function selectedIn(e: Element): string {
  const selection = getSelection();
  const all = selection?.rangeCount ? selection.getRangeAt(0) : null;
  if (!all?.intersectsNode(e)) return "";
  const part = document.createRange();
  part.selectNodeContents(e);
  if (all.compareBoundaryPoints(Range.START_TO_START, part) > 0) part.setStart(all.startContainer, all.startOffset);
  if (all.compareBoundaryPoints(Range.END_TO_END, part) < 0) part.setEnd(all.endContainer, all.endOffset);
  return part.toString();
}

/** Fix is what Strongroom can do here about something that the vault does not let the user read, if anything. */
type Fix = (p: Problem) => Action | undefined;

/** Value shows a secret when asked, for a short time, and never by itself. offer takes what the menu of the secret has from here. */
function Value({ vault, name, version, older, offer, fix, closed, unread, due, allowed }: { vault: string; name: string; version: string; older: boolean; offer: (value: Entry[]) => void; fix: Fix } & Pick<Props, "closed" | "unread" | "due" | "allowed">) {
  const app = useContext(AppContext);
  const [value, setValue] = useState<string | null>(null);
  const [trouble, setTrouble] = useState<Problem | null>(null);
  const asking = useRef<AbortController>(null);
  const text = useRef<HTMLPreElement>(null);

  const hide = () => {
    asking.current?.abort();
    setValue(null);
  };
  const show = () => {
    hide();
    setTrouble(null);
    const stop = (asking.current = new AbortController());
    until(stop.signal, service.Reveal(vault, name, version)).then(
      (v) => stop.signal.aborted || setValue(v),
      (e) => stop.signal.aborted || setTrouble(problem(e)),
    );
  };
  useEffect(() => {
    const away = () => document.hidden && hide(); // also if it is still on its way
    document.addEventListener("visibilitychange", away);
    return () => {
      document.removeEventListener("visibilitychange", away);
      hide();
    };
  }, []);
  useEffect(() => {
    if (value === null) return;
    const timer = setTimeout(hide, visible);
    return () => clearTimeout(timer);
  }, [value]);
  // The vault looks for a role that reads values while this says that one is missing.
  useEffect(() => {
    if (trouble?.reason !== Reason.NoRole) return;
    unread(Date.now());
    return () => unread(0);
  }, [trouble]);
  // What Azure has refused before such a role was the user's says nothing about now. Nobody asks again but the user.
  useEffect(() => setTrouble((old) => (old?.reason === Reason.NoRole ? null : old)), [due]);
  // Nor does what it has refused for lack of a permission, once the policy allows more.
  useEffect(() => setTrouble((old) => (old?.reason === Reason.NoPolicy ? null : old)), [allowed]);

  // The browser would put it on the clipboard unmarked and for good. It asks
  // where the selection starts, so that can be anywhere in the window. And this
  // has to be there as soon as the value is, so it cannot be a later effect.
  useLayoutEffect(() => {
    if (value === null) return;
    const copy = (e: Event) => {
      const part = selectedIn(text.current!);
      if (!part && document.activeElement !== text.current) return; // it is about something else
      e.preventDefault();
      app.copy({ vault, name, version, older, part: part === value ? "" : part });
    };
    document.addEventListener("copy", copy);
    document.addEventListener("cut", copy);
    return () => {
      document.removeEventListener("copy", copy);
      document.removeEventListener("cut", copy);
    };
  }, [value, older]);
  const copy = () => app.copy({ vault, name, version, older });
  useKeys({ "mod+shift+c": copy });
  // The menu is drawn outside. It gets new entries when they say something else,
  // and each of them does what its button does by then.
  const hidden = value === null;
  const now = useRef({ copy, show, hide });
  now.current = { copy, show, hide };
  useLayoutEffect(() => {
    offer([
      { label: "Copy value", keys: ["mod", "shift", "C"], run: () => now.current.copy() },
      { label: hidden ? "Show value" : "Hide value", run: () => (hidden ? now.current.show() : now.current.hide()) },
    ]);
  }, [hidden]);

  return (
    <div className="value">
      {value === null ? (
        <p className="mask" role="img" aria-label="Hidden value">
          ••••••••••••
        </p>
      ) : (
        // macOS offers to search the web for selected text, and to translate it.
        <pre ref={text} tabIndex={0} onContextMenu={(e) => e.preventDefault()}>
          {value}
        </pre>
      )}
      {value && ends(value) && <p className="hint">This value {ends(value)}. Copying keeps that.</p>}
      {value === "" && <p className="hint">This value is empty.</p>}
      {trouble && <Trouble problem={trouble} vault={vault} fix={fix(trouble)} {...closed} />}
      {/* A value is copied or shown at a press that was made for it, and never because Enter is still down from something else. */}
      <div className="buttons">
        <button className="primary" title={`Copy (${shortcut("mod", "shift", "C")})`} onKeyDown={unheld} onClick={copy}>
          <Icon.Copy />
          Copy value
        </button>
        <button onKeyDown={unheld} onClick={value === null ? show : hide}>
          {value === null ? <Icon.Eye /> : <Icon.EyeOff />}
          {value === null ? "Show value" : "Hide value"}
        </button>
      </div>
    </div>
  );
}

type PartProps = { vault: string; name: string; version: string; again: string; looks: number; allowed: number; fix: Fix };

/**
 * useRead is useLoad for what the details read by themselves, which is never a value. What the vault has refused of
 * it for lack of a permission is read again once, when Go has said that the user's access policy allows what they
 * ticked, and the refusal goes meanwhile. What the details had read stays as it is: it says nothing about the policy,
 * and a vault that does not go by its new policy yet could refuse it, so that the details would lose what they showed.
 */
function useRead<T>(key: string, load: Parameters<typeof useLoad<T>>[1], { again, looks, allowed }: Pick<PartProps, "again" | "looks" | "allowed">) {
  const [since, setSince] = useState(0); // the last yes that something refused was read again for
  const read = useLoad(key, load, { again: `${again} ${since}`, looks, wait: pause });
  const refused = read.problem?.reason === Reason.NoPolicy;
  useEffect(() => {
    if (refused) setSince(allowed);
  }, [allowed]);
  return read;
}

function KeyPart({ vault, name, version, again, looks, allowed, fix }: PartProps) {
  const { session } = useContext(AppContext);
  const key = useRead(version || "current", () => service.KeyDetails(vault, name, version), { again, looks, allowed });
  return (
    <>
      {key.problem && <Trouble problem={key.problem} vault={vault} role={roleFor(Kind.Key)} fix={fix(key.problem)} retry={key.reload} />}
      {key.value && (
        <>
          <h3>Key</h3>
          <dl>
            <Fact name="Type">{key.value.type}</Fact>
            <Fact name="Used to">{key.value.operations?.join(", ")}</Fact>
          </dl>
          <PEM label="Public key" text={key.value.publicKey} />
          {key.value.publicKey && <Files key={session.connection} vault={vault} files={[{ label: "Save public key", save: () => service.ExportKey(vault, name, version) }]} />}
        </>
      )}
    </>
  );
}

function CertificatePart({ vault, name, version, again, looks, allowed, fix }: PartProps) {
  const { session } = useContext(AppContext);
  const { value, problem, reload } = useRead(version || "current", () => service.CertificateDetails(vault, name, version), { again, looks, allowed });
  return (
    <>
      {problem && <Trouble problem={problem} vault={vault} role={roleFor(Kind.Certificate)} fix={fix(problem)} retry={reload} />}
      {value && (
        <>
          <h3>Certificate</h3>
          <dl>
            <Fact name="Subject">{value.subject}</Fact>
            <Fact name="Issuer">{value.issuer}</Fact>
            <Fact name="Names">{value.names?.join(", ")}</Fact>
            <Fact name="Serial number" code>{value.serial}</Fact>
            <Fact name="Thumbprint" code>{value.thumbprint}</Fact>
            <Fact name="Format">{value.contentType}</Fact>
          </dl>
          <PEM label="Certificate, without its private key" text={value.pem} />
          <Files
            key={session.connection}
            vault={vault}
            files={[
              { label: "Save certificate", save: () => service.ExportCertificate(vault, name, version, false) },
              ...(value.exportable ? [{ label: "Save with private key", save: () => service.ExportCertificate(vault, name, version, true), password: true }] : []),
            ]}
          />
        </>
      )}
    </>
  );
}

const PEM = ({ label, text }: { label: string; text: string }) =>
  text ? <textarea readOnly {...typed} aria-label={label} title={label} rows={6} value={text} onFocus={(e) => e.target.select()} /> : null;

/**
 * Files offers to save something where the user wants it. A file with a private
 * key gets a password, which Go forgets with the session.
 */
function Files({ vault, files }: { vault: string; files: { label: string; save: () => CancellablePromise<Exported | null>; password?: boolean }[] }) {
  const app = useContext(AppContext);
  const [done, setDone] = useState<{ file: string; password?: boolean } | null>(null);
  const [trouble, setTrouble] = useState<{ problem: Problem; password?: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const asking = useRef<AbortController>(null);
  useEffect(() => () => asking.current?.abort(), []);

  const start = ({ save, password }: (typeof files)[number]) => {
    if (busy) return;
    setBusy(true);
    setDone(null);
    setTrouble(null);
    const stop = (asking.current = new AbortController());
    until(stop.signal, save()).then(
      (saved) => {
        setBusy(false);
        if (!saved) return; // the user has changed their mind
        setDone({ file: saved.file, password });
        if (password) app.holdsPassword(saved.file, saved.seconds);
      },
      (e) => {
        if (stop.signal.aborted) return;
        setBusy(false);
        setTrouble({ problem: problem(e), password });
      },
    );
  };
  // A private key is a secret, so its file is one with a secret.
  const why = (f: (typeof files)[number]) => (f.password ? noFiles(app) : "");
  return (
    <>
      <div className="buttons">
        {files.map((f) => (
          <button key={f.label} aria-disabled={busy || !!why(f)} title={why(f) || undefined} onClick={() => why(f) || start(f)}>
            {f.label}
          </button>
        ))}
      </div>
      {trouble && <Trouble problem={trouble.problem} vault={vault} role={trouble.password ? "Key Vault Certificate User" : roleFor(Kind.Key)} />}
      <div role="status">
        {done && (
          <p>
            Saved as <bdi>{done.file}</bdi>.{done.password && " Its password has been copied. Put that somewhere safe before you close these details: without it, nobody can open the file."}
          </p>
        )}
      </div>
      {done?.password && (
        <div className="buttons">
          <button onClick={() => app.copyPassword(done.file)}>
            <Icon.Copy />
            Copy its password
          </button>
        </div>
      )}
    </>
  );
}
