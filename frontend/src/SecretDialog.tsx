import { useContext, useEffect, useId, useLayoutEffect, useRef, useState, type ChangeEvent, type FormEvent, type ReactNode } from "react";
import { problem, service, until, type Item, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { ends, first, last, local, moment } from "./format";
import { visible } from "./hooks";
import * as Icon from "./icons";
import { random } from "./random";
import { typed } from "./Sidebar";
import { Trouble } from "./Trouble";

// What Azure takes: 25 KB in a value, and 15 tags.
const size = 25_600;
const tagLimit = 15;

/** Writing is what the user is about to save: a new secret, unless there is an item. */
export type Writing = {
  /** item is the version to edit, or the current one if it gets a successor, as the user has seen it. */
  item?: Item;
  edit?: boolean;
  older?: boolean;
};

type Props = Writing & {
  vault: string;
  /** saved gets what Azure has saved. It gets nothing if that is uncertain. */
  saved: (secret?: Item) => void;
  /** many is for somebody who has them in a file. */
  many: () => void;
  close: () => void;
};

/** date is the time in a field, if it is wanted. What was there stays as it was, although a field may show it without its seconds. */
const date = (field: string | null, was?: string | null) => (was && field === local(was) ? was : field && new Date(field).toISOString());

/** wrong has a field refuse to be sent, and say why. */
const wrong = (why: string | false) => (field: HTMLInputElement | HTMLTextAreaElement | null) => field?.setCustomValidity(why || "");

/** reveal brings something new into view, once. */
export const reveal = (e: HTMLElement | null) => e?.scrollIntoView({ block: "nearest" });

/** SecretDialog is where people type a new secret, a new version of one, or what describes a version. */
export function SecretDialog({ vault, item, edit, older, saved, many, close }: Props) {
  const { session } = useContext(AppContext);
  const dates = edit ? item : undefined; // a new version starts without any
  const [name, setName] = useState(item?.name ?? "");
  const [value, setValue] = useState("");
  const [enabled, setEnabled] = useState(edit ? item!.enabled : true);
  const [expires, setExpires] = useState(local(dates?.expires ?? null) || null);
  const [notBefore, setNotBefore] = useState(local(dates?.notBefore ?? null) || null);
  const [contentType, setContentType] = useState(item?.contentType ?? "");
  const [tags, setTags] = useState<[name: string, value: string][]>(Object.entries(item?.tags ?? {}) as [string, string][]);
  const [busy, setBusy] = useState(false);
  const [trouble, setTrouble] = useState<Problem | null>(null);
  const asking = useRef<AbortController>(null);
  const addTag = useRef<HTMLButtonElement>(null);
  const submit = useRef<HTMLButtonElement>(null);
  useEffect(() => () => asking.current?.abort(), []);
  useEffect(() => setTrouble(null), [session.connection]); // signing in may have solved it

  // The browser has checked the fields. Go asks the user before it saves anything.
  const save = (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    submit.current!.focus(); // the fields are about to let go of the keyboard
    setBusy(true);
    setTrouble(null);
    const stop = (asking.current = new AbortController());
    const to = {
      enabled,
      expires: date(expires, dates?.expires),
      notBefore: date(notBefore, dates?.notBefore),
      contentType,
      tags: Object.fromEntries(tags.filter(([name]) => name)),
    };
    const from = item ? { enabled: item.enabled, expires: item.expires, notBefore: item.notBefore, contentType: item.contentType, tags: item.tags } : null;
    const call = edit ? service.SaveProperties(vault, name, item!.version, from!, to) : service.SaveSecret(vault, name, value, from, to);
    until(stop.signal, call).then(
      (secret) => {
        setBusy(false);
        if (!secret) return; // the user has said no
        saved(secret);
        close();
      },
      (e) => {
        if (stop.signal.aborted) return;
        setBusy(false);
        setTrouble(problem(e));
      },
    );
  };
  const cancel = () => {
    if (busy || trouble) saved(); // it may be too late, or the last try may have got through
    close();
  };
  const tag = (at: number, to: [string, string]) => setTags(tags.map((t, i) => (i === at ? to : t)));

  return (
    <Dialog title={edit ? `Edit ${name}` : item ? `New version of ${name}` : `New secret in ${vault}`} close={cancel}>
      {older && <p>This is an older version, from {moment(item!.created)}.</p>}
      <form onSubmit={save}>
        <fieldset disabled={busy}>
          {!item && (
            <Field label="Name">
              {(field) => <input {...field} {...typed} required pattern="[0-9A-Za-z\-]{1,127}" title="Letters, digits and hyphens" value={name} onChange={(e) => setName(e.target.value)} />}
            </Field>
          )}
          {!edit && <Value value={value} set={setValue} />}
          <div className="checks">
            <label className="check">
              <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
              Enabled
            </label>
            <Moment label="Valid from" value={notBefore} set={setNotBefore} />
            <Moment label="Expires" value={expires} set={setExpires} />
            {!edit && item?.expires && (
              <p className="hint">
                The current version {Date.parse(item.expires) < Date.now() ? "expired" : "expires"} on {moment(item.expires)}.
              </p>
            )}
          </div>
          <Field label="Content type">{(field) => <input {...field} {...typed} maxLength={255} value={contentType} onChange={(e) => setContentType(e.target.value)} />}</Field>
          <fieldset>
            <legend>Tags</legend>
            {tags.map(([name, value], i) => (
              <div key={i} className="tag">
                <input
                  {...typed}
                  aria-label={`Name of tag ${i + 1}`}
                  placeholder="Name"
                  autoFocus={!name && !value}
                  required={!!value}
                  ref={wrong(!!name && tags.findIndex(([other]) => other === name) < i && "Another tag has this name.")}
                  value={name}
                  onChange={(e) => tag(i, [e.target.value, value])}
                />
                <input {...typed} aria-label={`Value of tag ${i + 1}`} placeholder="Value" value={value} onChange={(e) => tag(i, [name, e.target.value])} />
                <button
                  type="button"
                  className="quiet"
                  aria-label={`Remove tag ${name || i + 1}`}
                  title="Remove"
                  onClick={() => {
                    setTags(tags.filter((_, at) => at !== i));
                    addTag.current?.focus();
                  }}
                >
                  <Icon.Close />
                </button>
              </div>
            ))}
            <button type="button" ref={addTag} aria-disabled={tags.length >= tagLimit} onClick={() => tags.length < tagLimit && setTags([...tags, ["", ""]])}>
              <Icon.Plus />
              Add a tag
            </button>
            <p className="hint">Everyone who can list this vault can read the tags and the content type.</p>
          </fieldset>
        </fieldset>
        {trouble && (
          <div ref={reveal}>
            <Trouble problem={trouble} vault={vault} change="save" name={item?.name} />
          </div>
        )}
        <div className="buttons">
          {!item && !busy && (
            <button type="button" onClick={many}>
              Import many from a file
            </button>
          )}
          <p role="status">{busy && "Saving…"}</p>
          <button type="button" onClick={cancel}>
            Cancel
          </button>
          <button ref={submit} className="primary" aria-disabled={busy}>
            {item ? "Save" : "Create"}
          </button>
        </div>
      </form>
    </Dialog>
  );
}

type FieldProps = { id: string; "aria-describedby"?: string; "aria-invalid"?: true };

/** Field is a field with its label, and with what is wrong with it, if anything, above its hint. A screen reader reads both with the field, and hears that it is wrong. */
export function Field({ label, hint, error, children }: { label: string; hint?: ReactNode; error?: ReactNode; children: (field: FieldProps) => ReactNode }) {
  const id = useId();
  const about = [error && `${id}error`, hint && `${id}hint`].filter(Boolean).join(" ");
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {children({ id, "aria-describedby": about || undefined, "aria-invalid": error ? true : undefined })}
      {error && <div id={`${id}error`}>{error}</div>}
      {hint && (
        <p id={`${id}hint`} className="hint">
          {hint}
        </p>
      )}
    </div>
  );
}

/**
 * Moment is a date and time, or null. It takes a box to tick: some browsers show
 * today in an empty field, and to empty one takes a key for each part of it.
 */
export const Moment = ({ label, value, set }: { label: string; value: string | null; set: (value: string | null) => void }) => (
  <div className="moment">
    <label className="check">
      <input type="checkbox" checked={value !== null} onChange={(e) => set(e.target.checked ? "" : null)} />
      {label}
    </label>
    {value !== null && (
      <input type="datetime-local" aria-label={`${label}, date and time`} required min={first} max={last} value={value} onChange={(e) => set(e.target.value)} />
    )}
  </div>
);

/** lineBreak stands for one in a password field. Unicode keeps it for such uses, so no text has it. */
const lineBreak = "\uFDD0";

/**
 * Value is the field for a secret. While it is hidden, it is in a password field:
 * systems keep what is in there from other programs, also from those that read
 * the screen to people. Those fields have no line breaks, so others stand for
 * them. To see and to type some takes a larger field.
 */
function Value({ value, set }: { value: string; set: (value: string) => void }) {
  const [shown, setShown] = useState(false);
  const [lines, setLines] = useState(false); // whether it has had line breaks
  const larger = shown && lines;
  const field = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  const place = useRef<[from: number, to: number] | null>(null); // where the keyboard goes on once the field has changed
  const show = (on: boolean) => {
    const { selectionStart, selectionEnd } = field.current!;
    place.current = document.activeElement === field.current ? [selectionStart!, selectionEnd!] : null;
    setShown(on);
  };
  useLayoutEffect(() => {
    if (!place.current) return;
    field.current!.focus();
    field.current!.setSelectionRange(...place.current);
    place.current = null;
  });
  useLayoutEffect(() => {
    const at = field.current!;
    at.setCustomValidity(new TextEncoder().encode(value).length > size ? "Azure takes up to 25 KB." : "");
    // Pasted, dropped or put there by another program: a field without line
    // breaks would turn them into spaces. React has no event for this.
    const insert = (e: InputEvent) => {
      const text = e.data?.replace(/\r\n?/g, "\n"); // as in every larger field
      if (larger || !text?.includes("\n")) return;
      e.preventDefault();
      const before = value.slice(0, at.selectionStart!) + text;
      place.current = [before.length, before.length];
      set(before + value.slice(at.selectionEnd!));
      setLines(true);
    };
    at.addEventListener("beforeinput", insert);
    return () => at.removeEventListener("beforeinput", insert);
  }, [value, larger]);
  useEffect(() => {
    if (!shown) return;
    const hide = () => show(false);
    const timer = setTimeout(hide, visible);
    document.addEventListener("visibilitychange", hide);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", hide);
    };
  }, [shown, value]);

  const refuse = (e: { preventDefault: () => void }) => e.preventDefault();
  const common = {
    ...typed,
    ref: field,
    required: true,
    value: shown ? value : value.replaceAll("\n", lineBreak),
    onChange: (e: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => set(e.target.value.replaceAll(lineBreak, "\n")),
    onCopy: refuse, // the browser would leave it on the clipboard, unmarked and for good
    onCut: refuse,
    onContextMenu: refuse, // and macOS would offer to search the web for it
  };
  const length = [...value].length;
  const count = value.replace(/\n$/, "").split("\n").length;
  return (
    <Field
      label="Value"
      hint={
        !value ? (
          <button
            type="button"
            className="alone"
            onClick={() => {
              set(random());
              field.current!.focus();
            }}
          >
            Generate a random value
          </button>
        ) : (
          <>
            {`${length.toLocaleString("en")} ${length === 1 ? "character" : "characters"}${count > 1 ? ` in ${count.toLocaleString("en")} lines` : ""}.`}
            {ends(value) && ` The value ${ends(value)}. `}
            {ends(value) && (
              <button
                type="button"
                onClick={() => {
                  set(value.trim());
                  field.current!.focus();
                }}
              >
                Remove
              </button>
            )}
          </>
        )
      }
    >
      {(props) => (
        <div className="typed">
          {larger ? <textarea {...props} {...common} rows={5} /> : <input {...props} {...common} type={shown ? "text" : "password"} />}
          <button type="button" className="quiet" aria-label="Show the value" title={shown ? "Hide the value" : "Show the value"} aria-pressed={shown} onClick={() => show(!shown)}>
            {shown ? <Icon.EyeOff /> : <Icon.Eye />}
          </button>
        </div>
      )}
    </Field>
  );
}
