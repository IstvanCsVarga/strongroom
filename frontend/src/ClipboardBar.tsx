import { useCallback, useEffect, useRef, useState } from "react";
import { Kind, problem, Reason, service, type Problem } from "./api";
import type { Place, Secret } from "./context";
import { Copy } from "./icons";
import { capital, Trouble, type Closed } from "./Trouble";

type Copied = {
  /**
   * there is what is on the clipboard. Its time is up at until, or never if that
   * is Infinity. What is plain is no secret, and nobody has to look after it.
   */
  there?: { what: string; until: number; plain?: boolean };
  /** last is a try that has not put anything there, or not yet. refused is the vault that has refused a secret for lack of a role, and when. */
  last?: { name: string; problem?: Problem; refused?: { vault: string; at: number } };
};

const password = (file: string) => `the password for ${file}`;

/** useClipboard copies secrets and knows what has become of them. */
export function useClipboard() {
  const [copied, setCopied] = useState<Copied>({});
  const tries = useRef({ last: 0, there: 0 });
  /** gone is for what is not there any more, whatever may have come after it. */
  const gone = useCallback((what: Copied["there"]) => setCopied((old) => (old.there === what ? { last: old.last } : old)), []);
  const put = (mine: number, what: string, seconds: number, plain?: boolean) => {
    if (mine < tries.current.there) return; // a later one has replaced it
    tries.current.there = mine;
    const there = { what, until: seconds ? Date.now() + seconds * 1000 : Infinity, plain };
    setCopied(({ last }) => ({ there, last: mine === tries.current.last ? undefined : last }));
  };
  const take = (name: string, what: string, call: PromiseLike<number>, plain?: boolean, vault?: string) => {
    const mine = ++tries.current.last;
    setCopied(({ there }) => ({ there, last: { name } }));
    call.then(
      (seconds) => put(mine, what, seconds, plain),
      // Go leaves what is on the clipboard there.
      (e) => {
        if (mine !== tries.current.last) return;
        const failed = problem(e);
        setCopied(({ there }) => ({ there, last: { name, problem: failed, refused: vault && failed.reason === Reason.NoRole ? { vault, at: Date.now() } : undefined } }));
      },
    );
  };
  return {
    copied,
    copy: ({ vault, name, version = "", older, part = "" }: Secret) => {
      const only = [part && "a part", older && "an older version"].filter(Boolean).join(" of ");
      take(name, `${name} from ${vault}${only && ` (only ${only})`}`, service.Copy(vault, name, version, part), false, vault);
    },
    copyAddress: ({ vault, kind = Kind.$zero, name = "", version = "", reference = false }: Place) => {
      // With a version it stays with that version, also when the item gets a new one.
      const what = `${reference ? "the reference to" : "the address of"} ${name || vault}${version && " with its version"}`;
      // Go never clears an address, and has no answer to this call.
      take(what, capital(what), service.CopyAddress(vault, kind, name, version, reference).then(() => 0), true);
    },
    copyName: ({ vault, kind = Kind.$zero, name = "" }: Place) => {
      const what = `the name of ${name || vault}`;
      // Nor does Go clear a name, or have an answer to this one.
      take(what, capital(what), service.CopyName(vault, kind, name).then(() => 0), true);
    },
    copyPassword: (file: string) => take(password(file), capital(password(file)), service.CopyPassword()),
    holdsPassword: (file: string, seconds: number) => put(++tries.current.last, capital(password(file)), seconds),
    clear: () =>
      void service.ClearClipboard().then(
        () => gone(copied.there),
        (e) => setCopied(({ there }) => ({ there, last: { name: "", problem: problem(e) } })),
      ),
    gone,
    /** forget drops the last try, and what may still be heard of it. */
    forget: useCallback(() => {
      tries.current.last++;
      setCopied(({ there }) => ({ there }));
    }, []),
  };
}

/** ClipboardBar says what has become of a copy. has is what a vault has for a secret that it has refused for lack of a role. */
export function ClipboardBar({ copied: { there, last }, clear, gone, forget, has }: Pick<ReturnType<typeof useClipboard>, "copied" | "clear" | "gone" | "forget"> & { has?: { vault: string; closed: Closed } }) {
  const [now, setNow] = useState(Date.now());
  const [seen, setSeen] = useState(0); // when Go has last said that it is still there
  // The buttons go away once they have done their job. Then the keyboard goes
  // back to what had it before the bar.
  const before = useRef<Element | null>(null);
  const handBack = useCallback((button: HTMLButtonElement | null) => () => {
    if (button === document.activeElement) (before.current as HTMLElement | null)?.focus();
  }, []);

  const until = there?.until ?? Infinity;
  useEffect(() => {
    setNow(Date.now());
    if (until === Infinity) return;
    const timer = setInterval(() => setNow(Date.now()), 250);
    return () => clearInterval(timer);
  }, [until]);
  // Only Go knows whether it is still there. Something else may have been copied,
  // and clearing can take a few tries while another app uses the clipboard.
  const up = now >= until;
  useEffect(() => {
    if (!there) return;
    const ask = () => void service.OnClipboard().then((yes) => (yes ? setSeen(Date.now()) : gone(there)));
    if (up) ask();
    const timer = setInterval(ask, 1000);
    return () => clearInterval(timer);
  }, [there, up]);
  const late = seen > until + 2000;
  useEffect(() => {
    if (!there?.plain) return;
    const timer = setTimeout(() => gone(there), 4000);
    return () => clearTimeout(timer);
  }, [there]);

  const status = [
    last && !last.problem && `Copying ${last.name}…`,
    there && `${there.what} ${last || late ? "is still on the clipboard" : until === Infinity && !there.plain ? "stays on the clipboard until you copy something else" : "is on the clipboard"}.`,
    late && "It could not be cleared yet.",
  ];
  return (
    <aside
      className={there || last ? "clipboard open" : "clipboard"}
      aria-label="Clipboard"
      onFocus={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) before.current = e.relatedTarget;
      }}
    >
      {/* What a vault has is for the copy that it has refused so, and for nothing else that goes wrong here. */}
      {last?.problem && <Trouble problem={last.problem} {...(has && has.vault === last.refused?.vault ? has.closed : undefined)} />}
      <div>
        {(there || last) && <Copy />}
        {/* The countdown is left out of what screen readers announce. */}
        <p role="status">{status.filter(Boolean).join(" ")}</p>
        {there && until !== Infinity && !late && <span className="countdown">Cleared in {Math.max(1, Math.ceil((until - now) / 1000))} s</span>}
        {(last?.problem || (there && until === Infinity && !there.plain)) && (
          <button ref={handBack} onClick={last ? forget : () => gone(there)}>
            Dismiss
          </button>
        )}
        {there && until !== Infinity && (
          <button ref={handBack} onClick={clear}>
            Clear now
          </button>
        )}
      </div>
    </aside>
  );
}
