import { useContext, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type RefObject } from "react";
import { address, possible, type Target } from "./address";
import { Kind, service, type Vault } from "./api";
import { AppContext, type App } from "./context";
import { Chosen, Filter, fits, key, offer } from "./Filter";
import { tenantName } from "./format";
import { mac, shortcut, useSearch, useWhen, type Loaded } from "./hooks";
import * as Icon from "./icons";
import { asks, Menu, pointer, under, type At } from "./Menu";
import { help, Trouble } from "./Trouble";

/** typed are the attributes of every field, so that nothing that is typed is kept, checked or changed. */
export const typed = { autoComplete: "off", autoCorrect: "off", autoCapitalize: "off", spellCheck: false } as const;

type Props = {
  vaults: Loaded<Vault[] | null>;
  tabs: string[]; // the vaults that are open
  active: string;
  open: (name: string, item?: Target) => void;
  search: RefObject<HTMLInputElement | null>;
  ask: (dialog: "settings" | "tenants") => void;
  /** look goes on inside the vaults, with what was typed if anything was. */
  look: (query: string) => void;
  /** compare puts the secrets of a vault next to those of another one, which does not open it. */
  compare: (name: string) => void;
};

export function Sidebar({ vaults, tabs, active, open, search, ask, look, compare }: Props) {
  const app = useContext(AppContext);
  const lists = useId();
  const [query, setQuery] = useState("");
  const [asked, setMenu] = useState<{ vault: string; at: At } | null>(null); // the menu of a vault
  const [chosen, setChosen] = useState<string[]>([]); // what the filter is set to, which nothing keeps
  const wanted = query.trim();
  const exact = address(query); // which is not a name to search for
  const { found, settled } = useSearch(exact ? "" : query, () => service.FindVaults(wanted), [vaults.value]);

  const all = vaults.value ?? [];
  const pins = [...(app.settings.pins ?? [])].sort();
  const folded = app.settings.folded?.[app.session.tenant] ?? [];
  // A name sticks to the top while its vaults go by. Once they are folded away
  // it is back at its place, which can be far above what the list shows.
  const away = useRef<Element | null>(null);
  useEffect(() => {
    away.current?.scrollIntoView({ block: "nearest" });
    away.current = null;
  }, [folded.join(" ")]);
  const listed = (name: string) => all.some((v) => v.name.toLowerCase() === name.toLowerCase());
  // The list is drawn anew for every move of its edge and every letter that is typed. What there is to choose
  // from is the same then, and working it out takes a while where there are thousands of vaults.
  const filter = useMemo(() => offer(all, chosen), [vaults.value, chosen]);
  const choose = (on: typeof filter.on) => setChosen(on.map(key));
  // A vault shows if it fits both what is typed and the filter. Azure has not said where a pinned vault is that
  // it does not list, so that one fits no filter.
  const named = all.filter((v) => !exact && (!found || found.has(v.name)));
  const kept = exact ? [] : found ? pins.filter((p) => !listed(p) && p.toLowerCase().includes(wanted.toLowerCase())) : pins;
  const matches = named.filter((v) => fits(v, filter.on));
  const pinned = filter.on.length ? kept.filter((p) => matches.some((v) => v.name.toLowerCase() === p.toLowerCase())) : kept;
  // Azure keeps some subscriptions' names to itself. Those go last, with their ID.
  const subscriptions = [...new Map(matches.map((v) => [v.subscriptionId, v.subscription]))].sort(
    ([a, nameA], [b, nameB]) => Number(a === nameA) - Number(b === nameB) || nameA.localeCompare(nameB) || a.localeCompare(b),
  );
  const groups = [
    { id: "", name: "Pinned", vaults: pinned },
    ...subscriptions.map(([id, name]) => ({ id, name, vaults: matches.filter((v) => v.subscriptionId === id).map((v) => v.name).sort() })),
  ].filter((g) => g.vaults.length);
  const same = (name: string) => name.toLowerCase() === wanted.toLowerCase();
  const byName = possible(wanted) && !listed(wanted) && !pins.some(same);
  const names = groups.flatMap((g) => g.vaults);
  // What is typed can be the whole name of a vault that the filter hides. Enter is for that vault then, and not
  // for the one that the list shows first: nobody has asked for that one.
  const whole = all.find((v) => same(v.name));
  const hidden = filter.on.length > 0 && (whole ? !fits(whole, filter.on) : pins.some(same));
  const first = wanted && !exact && !hidden && (names.find(same) ?? names[0] ?? (byName ? wanted : ""));
  const unfit = !groups.length && named.length + kept.length > 0; // there are vaults to show, and the filter leaves none of them

  const go = (name: string, item?: Target) => {
    setQuery("");
    open(name, item);
  };
  const openFirst = useWhen(settled && !vaults.busy, query, () => (exact ? go(exact.vault, exact.item) : first && go(first)));
  const keys = (e: KeyboardEvent) => {
    if (e.key === "Enter") openFirst();
    if (e.key === "Escape") {
      setQuery("");
      e.stopPropagation(); // it also closes things in the open vault
    }
  };
  const inside = () => {
    setQuery("");
    look(wanted);
  };
  // A right click is about a vault and does not open it. Nor does the key for menus.
  const menuOf = (vault: string) => ({
    onContextMenu: (e: MouseEvent) => {
      e.preventDefault();
      setMenu({ vault, at: pointer(e) });
    },
    onKeyDown: (e: KeyboardEvent) => {
      if (!asks(e)) return;
      e.preventDefault(); // the system would open its own
      setMenu({ vault, at: under(e.currentTarget) });
    },
  });
  // A vault that leaves the list takes its menu along, as a tab does, and the menu does not come back with it.
  const menu = asked && names.includes(asked.vault) ? asked : null;
  useEffect(() => {
    if (!menu) setMenu(null);
  }, [menu]);
  const fixed = pins.some((p) => p.toLowerCase() === menu?.vault.toLowerCase());
  // Go copies the name and the address of a vault that Azure lists here, or that
  // the user has opened, and compares no other. A pinned one can be neither: pins
  // are kept for all tenants.
  const strange = !!menu && !listed(menu.vault) && !tabs.includes(menu.vault.toLowerCase());
  const copies = strange ? { off: true, why: "Azure has not listed this vault for you in this tenant. Open it first." } : {};

  return (
    <nav className="sidebar" aria-label="Vaults">
      <header>
        <div className="find">
          <label className="search">
            <Icon.Search />
            <input ref={search} type="search" {...typed} maxLength={256} aria-label="Find a vault" placeholder="Find a vault" value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={keys} />
            {!query && <kbd>{shortcut("mod", "K")}</kbd>}
          </label>
          {all.length > 0 && <Filter {...filter} choose={choose} />}
        </div>
        {filter.on.length > 0 && <Chosen on={filter.on} choose={choose} />}
      </header>
      <div className="vaults">
        {/* Where screen readers listen: how many vaults the filter leaves, each time it changes, or that it leaves none.
            It comes before the vaults. After hundreds of them, the line that nobody sees would lie far below the window. */}
        <div role="status">
          {hidden ? (
            <p className="hint">
              The filter hides <b>{wanted}</b>.
            </p>
          ) : unfit ? (
            <p className="hint">
              {wanted && found ? (
                <>
                  Nothing that matches <b>{wanted}</b> fits the filter.
                </>
              ) : (
                "No vault fits the filter."
              )}
            </p>
          ) : (
            filter.on.length > 0 &&
            matches.length > 0 && (
              <p key={filter.on.map(key).join()} className="unseen">
                {/* A search leaves fewer than fit the filter, so with one it says how many are left of both. */}
                {matches.length} {found ? `${matches.length === 1 ? "vault is" : "vaults are"} listed.` : `${matches.length === 1 ? "vault fits" : "vaults fit"} the filter.`}
              </p>
            )
          )}
        </div>
        {(unfit || hidden) && (
          <button className="clear" onClick={() => setChosen([])}>
            Clear the filter
          </button>
        )}
        {groups.map(({ id, name: group, vaults }, i) => {
          // A search shows all that it has found, and nothing folds the pinned ones away.
          const shown = !id || !!found || !folded.includes(id.toLowerCase());
          return (
            <section key={id} role="group" aria-label={group}>
              <h3 title={id ? `${group}, subscription ${id}` : undefined}>
                {id && !found ? (
                  <button
                    aria-expanded={shown}
                    aria-controls={lists + i}
                    onClick={(e) => {
                      away.current = shown ? e.currentTarget.closest("section") : null;
                      void app.save(service.SetFolded(id, shown)).then(null, app.fail);
                    }}
                  >
                    <span>{group}</span>
                    {!shown && (
                      <>
                        {" "}
                        <small>
                          {vaults.length} <span className="unseen">{vaults.length === 1 ? "vault" : "vaults"}</span>
                        </small>
                      </>
                    )}
                    <Icon.Chevron />
                  </button>
                ) : (
                  <>
                    {!id && <Icon.Pinned />}
                    {group}
                  </>
                )}
              </h3>
              <div id={lists + i} hidden={!shown}>
                {vaults.map((name) => (
                  <div key={name} className="vault" data-active={name.toLowerCase() === active} {...menuOf(name)}>
                    <button aria-current={name.toLowerCase() === active} onClick={() => go(name)} title={name}>
                      <Icon.Vault />
                      <span>{name}</span>
                    </button>
                    {name === first && <Enter />}
                    <Pin name={name} />
                  </div>
                ))}
              </div>
            </section>
          );
        })}
        {exact && (
          <button className="by-name" onClick={() => go(exact.vault, exact.item)}>
            <span>
              Open <b>{exact.item?.name ?? exact.vault}</b>
              {exact.item && ` in ${exact.vault}`}
            </span>
            <Enter />
          </button>
        )}
        {byName && (
          <button className="by-name" onClick={() => go(wanted)}>
            <span>
              Open <b>{wanted}</b> by name
            </span>
            {wanted === first && <Enter />}
          </button>
        )}
        {!exact && all.length > 0 && (
          <button className="by-name look" onClick={inside}>
            <span>
              Look inside all vaults
              {wanted && (
                <>
                  {" "}
                  for <b>{wanted}</b>
                </>
              )}
            </span>
          </button>
        )}
        {vaults.busy && !vaults.value && <Skeleton />}
        {vaults.problem && <Trouble problem={vaults.problem} retry={vaults.reload} />}
        {vaults.value !== undefined && !all.length && !wanted && (
          <p className="hint">
            No vaults are listed for you in this tenant. You may still have access to one. If you know its name, type it above.
          </p>
        )}
        {wanted && !exact && found && !groups.length && !byName && !unfit && <p className="hint">No vault matches.</p>}
      </div>
      <Account ask={ask} />
      {menu && (
        <Menu
          label={menu.vault}
          at={menu.at}
          entries={[
            [
              { label: "Open", run: () => go(menu.vault) },
              { label: fixed ? "Unpin" : "Pin", run: () => pin(app, menu.vault, !fixed) },
            ],
            [
              { label: "Copy name", ...copies, run: () => app.copyName({ vault: menu.vault }) },
              { label: "Copy address", ...copies, run: () => app.copyAddress({ vault: menu.vault }) },
            ],
            // What an open vault has buttons for. As there, Go only finds the place in the portal of one that Azure lists.
            // The shortcut for a terminal is for the vault in front. The demo opens none, and only an open vault has a
            // line to say so, so its entry here is off and says why.
            [
              { label: "Compare with another vault…", ...copies, run: () => compare(menu.vault) },
              listed(menu.vault) && { label: "Open in the Azure portal", run: () => void service.OpenPortal(menu.vault, Kind.$zero, "").then(null, app.fail) },
              { label: "Open a terminal", ...copies, ...(app.settings.demo && { off: true, why: "The demo opens no terminal." }), ...(menu.vault.toLowerCase() === active && { keys: ["mod", "T"] }), run: () => void service.OpenTerminal(menu.vault).then(null, app.fail) },
            ],
            [!exact && all.length > 0 && { label: `Look inside all vaults${wanted && ` for ${wanted}`}`, run: inside }],
          ]}
          close={() => setMenu(null)}
        />
      )}
    </nav>
  );
}

/** Enter marks what the key would open. */
const Enter = () => <kbd aria-hidden="true">{mac ? "↩" : "Enter"}</kbd>;

/** pin puts a vault among the pinned ones, or takes it away from them. */
const pin = (app: App, name: string, pinned: boolean) => void app.save(service.SetPinned(name, pinned)).then(null, app.fail);

function Pin({ name }: { name: string }) {
  const app = useContext(AppContext);
  const pinned = !!app.settings.pins?.some((p) => p.toLowerCase() === name.toLowerCase());
  const label = `${pinned ? "Unpin" : "Pin"} ${name}`;
  return (
    <button className="quiet pin" aria-label={label} title={label} data-pinned={pinned} onClick={() => pin(app, name, !pinned)}>
      {pinned ? <Icon.Pinned /> : <Icon.Pin />}
    </button>
  );
}

function Account({ ask }: Pick<Props, "ask">) {
  const app = useContext(AppContext);
  const { tenant: id, account } = app.session;
  const known = app.tenants.value?.find((t) => t.id === id);
  const tenant = known ? tenantName(known) : app.tenants.busy ? "…" : id;
  const missing = app.tenants.problem && help(app.tenants.problem, "", app);
  const again = missing?.action ?? { label: "Try again", run: app.tenants.reload };
  return (
    <footer>
      {missing && (
        <p className="partly">
          <Icon.Warning />
          <span>Your other tenants are missing. {missing.title}.</span>
          <button onClick={again.run}>{again.label}</button>
        </p>
      )}
      <div>
        <button className="tenant" aria-haspopup="dialog" title={`Tenant: ${tenant}`} onClick={() => ask("tenants")}>
          <bdi>{tenant}</bdi>
          <Icon.Chevron />
        </button>
        <small title={account}>{account}</small>
      </div>
      {app.settings.demo && <span className="badge">Demo</span>}
      <button className="quiet" aria-label="Settings" title={`Settings (${shortcut("mod", ",")})`} onClick={() => ask("settings")}>
        <Icon.Sliders />
      </button>
    </footer>
  );
}

const Skeleton = () => (
  <div className="skeleton">
    <span className="unseen">Loading the vaults…</span>
    {[64, 48, 72, 56, 40, 60].map((width, i) => (
      <i key={i} style={{ width: `${width}%` }} />
    ))}
  </div>
);
