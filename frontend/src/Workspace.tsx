import { useContext, useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode } from "react";
import type { Target } from "./address";
import { service } from "./api";
import { CompareDialog } from "./CompareDialog";
import { AppContext } from "./context";
import { Behind } from "./Dialog";
import { Edge, sizes, useDragged } from "./Edge";
import { enter, shortcut, useKeys, useLoad } from "./hooks";
import * as Icon from "./icons";
import { InsideDialog } from "./InsideDialog";
import type { Doubt } from "./KeyDialog";
import { asks, Menu, pointer, under, type At } from "./Menu";
import { SettingsDialog } from "./SettingsDialog";
import { Sidebar } from "./Sidebar";
import { TenantDialog } from "./TenantDialog";
import { soon, VaultView, type Goal } from "./VaultView";

const scrollTo = (tab: HTMLElement | null) => tab?.scrollIntoView({ block: "nearest", inline: "nearest" });

const usual = 256; // of the list of vaults, as in the style sheet
const nothing: Doubt[] = []; // in doubt in a vault

/** Workspace is the window once somebody is signed in: vaults, and open ones in tabs. */
export function Workspace({ notices }: { notices: ReactNode }) {
  const app = useContext(AppContext);
  const vaults = useLoad("vaults", service.Vaults, { again: `${app.session.connection}` });
  const [tabs, setTabs] = useState<string[]>([]);
  const [active, setActive] = useState("");
  const [visits, setVisits] = useState(0);
  const [goal, setGoal] = useState<Goal | null>(null);
  const [behind, setBehind] = useState<string[]>([]); // vaults that have opened behind a dialog, until the user looks at them
  const [missed, setMissed] = useState<string[]>([]); // vaults that have said what has come of something while another one was in view, until the user looks at them
  const unseen = [...behind, ...missed]; // their tabs are marked alike
  const [dialog, setDialog] = useState<"settings" | "tenants" | null>(null);
  const [inside, setInside] = useState<string | null>(null); // what to find in all vaults
  const [left, setLeft] = useState(0); // how often that was given up
  const [copied, setCopied] = useState({ to: "", times: 0 }); // the vault that secrets were copied to last
  const [compared, compare] = useState(""); // the vault that is compared from the list of vaults
  const [menu, setMenu] = useState<{ tab: string; at: At } | null>(null); // of a tab
  // Until when Azure can take to act on a role that reads values, which the user has got for a vault. The role is
  // theirs whether the vault's tab is open or not, so this is kept here. It goes with all of the workspace when
  // somebody signs out, or when the session changes to another account or tenant.
  const [due, setDue] = useState<Record<string, number>>({});
  // The keys and certificates that Azure may have made in a vault, until a reading of that vault tells. Azure may be
  // at one whether the vault's tab is open or not, so they are kept here too, and go with the workspace as well.
  const [doubts, setDoubts] = useState<Record<string, Doubt[]>>({});
  // A copy that Azure has refused in that time is refused for that, as far as anybody knows. The bar with the
  // clipboard is told so here, and not by the vault: it is true whichever vault is in view, and when the tab of
  // this one is closed.
  const awaited = app.uncopied && app.uncopied.at < (due[app.uncopied.vault] ?? 0) ? app.uncopied.vault : "";
  useEffect(() => {
    if (!awaited) return;
    app.explain(awaited, { says: soon });
    return () => app.explain(awaited);
  }, [awaited]);
  const search = useRef<HTMLInputElement>(null);
  const inView = useRef(active); // for what is called long after it was made
  inView.current = active;

  const [wide, setWide] = useState(innerWidth); // the window
  useEffect(() => {
    const measure = () => setWide(innerWidth);
    addEventListener("resize", measure);
    return () => removeEventListener("resize", measure);
  }, []);
  const side = useDragged((width: number) => service.SetPaneWidth("sidebar", width));
  const chosen = side.dragged ?? app.settings.paneWidths?.sidebar ?? 0;
  // The list of a vault keeps its room, with the details at their narrowest beside it. A window that is too
  // small for that wins over what was chosen, but makes the list of vaults no narrower than it is by itself.
  const most = Math.max(usual, Math.min(sizes.sidebar[1], wide - sizes.list - sizes.details[0]));
  const width = Math.min(chosen || usual, most);

  /** view makes a tab the active one. However it got there, the user has looked at it then. */
  const view = (tab: string) => {
    setActive(tab);
    setBehind((old) => old.filter((t) => t !== tab));
    setMissed((old) => old.filter((t) => t !== tab));
  };
  const show = (tab: string, item?: Target) => {
    setTabs((old) => (old.includes(tab) ? old : [...old, tab]));
    setGoal((old) => (item ? { ...item, vault: tab, visit: (old?.visit ?? 0) + 1 } : old));
    // A vault can open long after it was asked for: once Go has heard a yes to
    // one that Azure does not list, or once the list of vaults is there. Nobody
    // gets past an open dialog to ask for a vault, so if a vault has one open
    // now, the user has turned to that since. It may hold what they have typed,
    // or wait for Azure's answer to a change. So that vault stays in view, and
    // the new one waits in its tab. The vaults' dialogs are all in main. The
    // dialog says that it is there, and its tab is marked. Nothing else moves.
    if (document.querySelector("main dialog[open]")) {
      if (tab !== inView.current) setBehind((old) => (old.includes(tab) ? old : [...old, tab]));
      return;
    }
    view(tab);
    setVisits((n) => n + 1);
  };
  // Vault names are the same in any case, so there is only one way to write them here.
  const open = (name: string, item?: Target) => {
    const tab = name.toLowerCase();
    if (tabs.includes(tab) || vaults.value?.some((v) => v.name.toLowerCase() === tab)) return show(tab, item);
    void service.AllowVault(tab).then((yes) => yes && show(tab, item), app.fail); // the user is asked about this one
  };
  const close = (...gone: string[]) => {
    const left = tabs.filter((t) => !gone.includes(t));
    setTabs(left);
    setBehind((old) => old.filter((t) => !gone.includes(t)));
    setMissed((old) => old.filter((t) => !gone.includes(t)));
    if (gone.includes(active)) view(left[Math.min(tabs.indexOf(active), left.length - 1)] ?? "");
    setGoal((old) => (old && gone.includes(old.vault) ? { ...old, vault: "" } : old)); // the user is done with it
    setMenu((old) => (old && gone.includes(old.tab) ? null : old)); // or all the tabs that are left would be its others
  };
  const arrived = (to: string) => setCopied((old) => ({ to: to.toLowerCase(), times: old.times + 1 }));
  // The first thing to do, also after the last tab is closed, is to open a vault.
  useEffect(() => {
    if (!active) search.current?.focus();
  }, [active]);
  // The button that has led to it is gone by then, and the keyboard would be nowhere.
  useEffect(() => {
    if (left) search.current?.focus();
  }, [left]);
  useKeys({
    "mod+k": () => enter(search.current),
    "mod+w": () => active && close(active),
    "mod+,": () => setDialog("settings"),
  });
  // As screen readers expect of tabs: the arrow keys go to one, Enter opens it.
  const keys = (e: KeyboardEvent<HTMLElement>) => {
    const all = [...e.currentTarget.querySelectorAll<HTMLElement>("[role=tab]")];
    const at = all.indexOf(e.target as HTMLElement);
    if (asks(e) && at >= 0) {
      e.preventDefault(); // the system would open its own
      return setMenu({ tab: tabs[at], at: under(all[at]) });
    }
    if (e.key === "Delete" || e.key === "Backspace") return close(tabs[at]);
    const to = { ArrowLeft: at - 1, ArrowRight: at + 1, Home: 0, End: -1 }[e.key];
    if (to === undefined) return;
    e.preventDefault(); // scrolling
    all.at(to % all.length)!.focus();
  };

  return (
    <div className="workspace" style={chosen ? ({ "--sidebar": `${width}px` } as CSSProperties) : undefined}>
      <Sidebar vaults={vaults} tabs={tabs} active={active} open={open} search={search} ask={setDialog} look={setInside} compare={(name) => compare(name.toLowerCase())} />
      <Edge label="Width of the list of vaults" value={width} min={sizes.sidebar[0]} max={most} follow={side.follow} keep={side.keep} />
      <main>
        <div className="tabs" role="tablist" aria-label="Open vaults" onKeyDown={keys}>
          {tabs.map((tab) => (
            <div
              key={tab}
              className="tab"
              data-active={tab === active}
              data-unseen={unseen.includes(tab)}
              ref={tab === active ? scrollTo : undefined}
              onAuxClick={(e) => e.button === 1 && close(tab)}
              onContextMenu={(e) => {
                e.preventDefault();
                setMenu({ tab, at: pointer(e) }); // which does not go to the tab
              }}
            >
              <button role="tab" aria-selected={tab === active} aria-keyshortcuts="Delete" tabIndex={tab === active ? 0 : -1} onClick={() => view(tab)} title={tab}>
                {tab}
                {unseen.includes(tab) && <span className="unseen">, not looked at yet</span>}
              </button>
              {/* Only for the mouse. A list of tabs has no place for other buttons. */}
              <button className="quiet" aria-hidden="true" tabIndex={-1} title={`Close ${tab}${tab === active ? ` (${shortcut("mod", "W")})` : ""}`} onClick={() => close(tab)}>
                <Icon.Close />
              </button>
            </div>
          ))}
        </div>
        <div className="notices">{notices}</div>
        <Behind.Provider value={behind}>
          {tabs.map((tab) => (
            <VaultView
              key={tab}
              name={tab}
              vault={vaults.value && (vaults.value.find((v) => v.name.toLowerCase() === tab) ?? null)}
              vaults={vaults.value ?? []}
              stale={copied.to === tab ? copied.times : 0}
              copied={arrived}
              active={tab === active}
              missed={() => setMissed((old) => (old.includes(tab) ? old : [...old, tab]))}
              room={wide - width}
              visits={visits}
              goal={goal?.vault === tab ? goal : null}
              due={due[tab] ?? 0}
              delay={(until) => setDue((old) => ({ ...old, [tab]: until }))}
              doubts={doubts[tab] ?? nothing}
              doubting={(change) => setDoubts((old) => ({ ...old, [tab]: change(old[tab] ?? nothing) }))}
            />
          ))}
          {/* The dialog that an open vault has a button for. It is a vault's dialog as that one is, so it is in main with it. */}
          {compared && <CompareDialog vault={compared} vaults={vaults.value ?? []} changed={arrived} close={() => compare("")} />}
        </Behind.Provider>
        {!active && (
          <div className="empty">
            <Icon.Vault />
            <h1>Open a vault</h1>
            <p>
              Choose one on the left, or press <kbd>{shortcut("mod", "K")}</kbd> and type a part of its name. The address of a secret leads right to it.
            </p>
          </div>
        )}
      </main>
      {menu && (
        <Menu
          label={menu.tab}
          at={menu.at}
          entries={[
            [
              { label: "Close", keys: menu.tab === active ? ["mod", "W"] : undefined, run: () => close(menu.tab) },
              tabs.length > 1 && { label: "Close the others", run: () => close(...tabs.filter((t) => t !== menu.tab)) },
            ],
          ]}
          close={() => setMenu(null)}
        />
      )}
      {dialog === "settings" && <SettingsDialog close={() => setDialog(null)} />}
      {dialog === "tenants" && <TenantDialog close={() => setDialog(null)} />}
      {inside !== null && (
        <InsideDialog
          query={inside}
          vaults={vaults.value?.length ?? 0}
          open={(vault, item) => {
            setInside(null);
            open(vault, item);
          }}
          close={() => {
            setInside(null);
            setLeft((n) => n + 1);
          }}
        />
      )}
    </div>
  );
}
