import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, onTestFinished, test, vi } from "vitest";
import { Kind, Reason } from "./api";
import { ada, cancelled, contents, contoso, days, fabrikam, go, item, next, trouble, vault } from "./test/go";
import { later, open, start } from "./test/setup";

const settings = { theme: "system", clipboardSeconds: 30, pins: [] as string[], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" } };
const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());

test("vaults are listed by subscription, pinned ones first", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["web-prod", "build-agents"] });
  start();
  const nav = await screen.findByRole("navigation", { name: "Vaults" });
  await within(nav).findByText("Production");
  expect(within(nav).getAllByRole("group").map((g) => [g.getAttribute("aria-label"), within(g).getAllByRole("button", { name: /^[a-z-]+$/ }).map((b) => b.textContent)])).toEqual([
    ["Pinned", ["build-agents", "web-prod"]],
    ["Development", ["sandbox"]],
    ["Production", ["payments-prod", "web-prod"]],
  ]);
});

// Not by colour alone: screen readers and high contrast need to know as well.
test("the open vault is marked in the list", async () => {
  const user = await open("payments-prod");
  const nav = within(screen.getByRole("navigation", { name: "Vaults" }));
  const marked = () => nav.getAllByRole("button", { current: true }).map((b) => b.textContent);
  expect(marked()).toEqual(["payments-prod"]);
  await user.click(nav.getByRole("button", { name: "web-prod" }));
  expect(marked()).toEqual(["web-prod"]);
});

// Azure allows any name, and the same one twice.
test("a subscription's name never replaces another group", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  const from = (name: string, subscription: string, subscriptionId: string) => ({ ...vault(name, subscription), subscriptionId });
  go.Vaults.mockResolvedValue([from("a-prod", "Pinned", "1"), from("b-prod", "Production", "2"), from("c-prod", "Production", "3")]);
  start();
  await screen.findByRole("button", { name: "a-prod" });
  expect(screen.getAllByRole("group").map((g) => [g.getAttribute("aria-label"), within(g).getAllByRole("button", { name: /^[a-z-]+$/ }).map((b) => b.textContent)])).toEqual([
    ["Pinned", ["build-agents"]],
    ["Pinned", ["a-prod"]],
    ["Production", ["b-prod"]],
    ["Production", ["c-prod"]],
  ]);
});

test("pinned vaults are found in any case", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["Build-Agents", "other"] });
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await user.type(screen.getByRole("searchbox", { name: "Find a vault" }), "build");
  await waitFor(() => expect(screen.queryByRole("button", { name: "other" })).toBeNull());
  expect(screen.getByRole("button", { name: "Build-Agents" })).toBeTruthy();
});

test("a pin holds in any case", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["Web-Prod"] });
  start();
  await screen.findByRole("button", { name: "web-prod" });
  expect(screen.getByRole("button", { name: "Unpin web-prod" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "Pin payments-prod" })).toBeTruthy();
});

test("pinning a vault is saved", async () => {
  const user = start();
  go.Settings.mockResolvedValue({ ...settings, pins: ["sandbox"] });
  await user.click(await screen.findByRole("button", { name: "Pin sandbox" }));
  expect(go.SetPinned).toHaveBeenCalledExactlyOnceWith("sandbox", true);
  await user.click((await screen.findAllByRole("button", { name: "Unpin sandbox" }))[0]);
  expect(go.SetPinned).toHaveBeenLastCalledWith("sandbox", false);
});

/** folding has Go keep what is folded away in Contoso, in lower case as it does. */
function folding(folded: string[] = []) {
  go.Settings.mockImplementation(async () => ({ ...settings, folded: { [contoso]: folded, [fabrikam]: ["development"] } }));
  go.SetFolded.mockImplementation(async (id, fold) => void (folded = [...folded.filter((f) => f !== id.toLowerCase()), ...(fold ? [id.toLowerCase()] : [])]));
}

test("the name of a subscription folds its vaults away, and shows them again", async () => {
  folding();
  const user = start();
  const nav = within(await screen.findByRole("navigation", { name: "Vaults" }));
  const name = await nav.findByRole("button", { name: "Production", expanded: true });
  const list = document.getElementById(name.getAttribute("aria-controls")!)!;
  expect(within(list).getAllByRole("button", { name: /^[a-z-]+$/ }).map((b) => b.textContent)).toEqual(["payments-prod", "web-prod"]);
  await user.click(name);
  expect(go.SetFolded).toHaveBeenCalledExactlyOnceWith("Production", true);
  // Folded away, it says how many vaults it has.
  expect(await nav.findByRole("button", { name: "Production 2 vaults", expanded: false })).toBe(name);
  expect(list.hidden).toBe(true);
  expect(nav.queryByRole("button", { name: "payments-prod" })).toBeNull();
  // The other one is open, though another tenant has it folded away.
  expect(nav.getByRole("button", { name: "Development", expanded: true })).toBeTruthy();
  expect(nav.getByRole("button", { name: "sandbox" })).toBeTruthy();
  await user.click(name);
  expect(go.SetFolded).toHaveBeenLastCalledWith("Production", false);
  expect(await nav.findByRole("button", { name: "payments-prod" })).toBeTruthy();
  expect(nav.getByRole("button", { name: "Production", expanded: true })).toBe(name);
  expect(list.hidden).toBe(false);
});

test("a vault that could not be pinned says why", async () => {
  go.SetPinned.mockRejectedValueOnce(trouble(Reason.Other, { message: "the settings could not be saved" }));
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Pin sandbox" }));
  expect(await screen.findByText(/the settings could not be saved/i)).toBeTruthy();
  expect(document.body.textContent).not.toContain("[object");
});

// The name sticks to the top while its vaults go by. Folded away, it is back at
// its place, which can be far above what the list shows.
test("a subscription that was folded away is brought back into view", async () => {
  folding();
  const seen: [Element, boolean][] = [];
  vi.spyOn(Element.prototype, "scrollIntoView").mockImplementation(function (this: Element, how) {
    seen.push([this, (how as ScrollIntoViewOptions).block === "nearest" && !!this.querySelector("div[hidden]")]);
  });
  const user = start();
  const nav = within(await screen.findByRole("navigation", { name: "Vaults" }));
  const name = await nav.findByRole("button", { name: "Production", expanded: true });
  seen.length = 0;
  await user.click(name);
  await nav.findByRole("button", { name: /^Production/, expanded: false });
  // Not before its vaults are away: until then the name is still where it sticks.
  await waitFor(() => expect(seen).toEqual([[nav.getByRole("group", { name: "Production" }), true]]));
  seen.length = 0;
  await user.click(name);
  await nav.findByRole("button", { name: "Production", expanded: true });
  expect(seen).toEqual([]);
});

test("a subscription that could not be folded away says why, and stays open", async () => {
  folding();
  go.SetFolded.mockRejectedValueOnce(trouble(Reason.Other, { message: "the settings could not be saved" }));
  const user = start();
  const name = await screen.findByRole("button", { name: "Production", expanded: true });
  await user.click(name);
  expect(await screen.findByText(/the settings could not be saved/i)).toBeTruthy();
  expect(name.getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("button", { name: "payments-prod" })).toBeTruthy();
});

// A screen reader says what the number counts.
test("a folded subscription says how many vaults it has", async () => {
  folding(["production", "development"]);
  start();
  const nav = within(await screen.findByRole("navigation", { name: "Vaults" }));
  expect((await nav.findByRole("button", { name: "Production 2 vaults", expanded: false })).textContent).toBe("Production 2 vaults");
  expect(nav.getByRole("button", { name: "Development 1 vault", expanded: false })).toBeTruthy();
});

test("folding takes only the keyboard", async () => {
  folding();
  const user = start();
  const name = await screen.findByRole("button", { name: "Development", expanded: true });
  name.focus();
  await user.keyboard("{Enter}");
  await waitFor(() => expect(name.getAttribute("aria-expanded")).toBe("false"));
  expect(screen.queryByRole("button", { name: "sandbox" })).toBeNull();
  expect(document.activeElement).toBe(name);
  await user.keyboard(" ");
  expect(await screen.findByRole("button", { name: "sandbox" })).toBeTruthy();
  expect(document.activeElement).toBe(name);
  expect(go.SetFolded.mock.calls).toEqual([["Development", true], ["Development", false]]);
});

// Whoever searches wants every match, whatever was folded away before.
test("a search shows what it finds in a folded subscription, and opens it", async () => {
  folding(["production"]);
  const user = start();
  const nav = within(await screen.findByRole("navigation", { name: "Vaults" }));
  await nav.findByRole("button", { name: "Production 2 vaults", expanded: false });
  const search = nav.getByRole("searchbox", { name: "Find a vault" });
  await user.type(search, "prod");
  await waitFor(() => expect(nav.queryByRole("button", { name: "sandbox" })).toBeNull());
  expect(within(nav.getByRole("group", { name: "Production" })).getAllByRole("button", { name: /^[a-z-]+$/ }).map((b) => b.textContent)).toEqual(["payments-prod", "web-prod"]);
  // A name that could hide a match is no button for as long.
  expect(nav.queryByRole("button", { name: /^Production/ })).toBeNull();
  await user.click(nav.getByRole("button", { name: "web-prod" }));
  expect(await screen.findByRole("tab", { name: "web-prod", selected: true })).toBeTruthy();
  // Without a search, it is folded away as before.
  expect(await nav.findByRole("button", { name: "Production 2 vaults", expanded: false })).toBeTruthy();
  expect(nav.queryByRole("button", { name: "payments-prod" })).toBeNull();
  await user.type(search, "pay{Enter}");
  expect(await screen.findByRole("tab", { name: "payments-prod", selected: true })).toBeTruthy();
  expect(go.SetFolded).not.toHaveBeenCalled();
});

test("a pinned vault stays where it is pinned when its subscription is folded away", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["web-prod"], folded: { [contoso]: ["production", ""] } });
  start();
  const nav = within(await screen.findByRole("navigation", { name: "Vaults" }));
  await nav.findByRole("button", { name: "Production 2 vaults", expanded: false });
  expect(nav.getAllByRole("group").map((g) => [g.getAttribute("aria-label"), within(g).queryAllByRole("button", { name: /^[a-z-]+$/ }).map((b) => b.textContent)])).toEqual([
    ["Pinned", ["web-prod"]],
    ["Development", ["sandbox"]],
    ["Production", []],
  ]);
  expect(nav.queryByRole("button", { name: /^Pinned/ })).toBeNull(); // nothing folds these away
});

test("searching and opening a vault takes only the keyboard", async () => {
  const user = start();
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find a vault" })));
  await screen.findByRole("button", { name: "payments-prod" });
  await user.keyboard("{Control>}k{/Control}pay");
  expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find a vault" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "web-prod" })).toBeNull());
  await user.keyboard("{Enter}");
  expect(await screen.findByRole("tab", { name: "payments-prod", selected: true })).toBeTruthy();
  expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find in payments-prod" }));
});

// Opening or copying from the list that was there before would be the wrong one.
test("Enter waits for the answer to what was typed", async () => {
  let asked = "";
  let answer!: () => void;
  const hold = (query: string, found: string[]) =>
    new Promise<string[]>((resolve) => {
      asked = query;
      answer = () => resolve(found);
    });
  const arrives = async (query: string) => {
    await waitFor(() => expect(asked).toBe(query));
    await act(async () => answer());
  };
  go.FindVaults.mockImplementation((query) => hold(query, ["payments-prod", "web-prod", "sandbox"].filter((name) => name.includes(query))));
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  for (const [i, [query, opened]] of [["web", "web-prod"], ["build-agents", "build-agents"], ["pay", "payments-prod"]].entries()) {
    await user.keyboard(`{Control>}k{/Control}${query}{Enter}`);
    expect(screen.queryAllByRole("tab")).toHaveLength(i);
    await arrives(query);
    expect(await screen.findByRole("tab", { name: opened, selected: true })).toBeTruthy();
  }

  await waitFor(() => expect(rows()).toHaveLength(5));
  go.FindItems.mockImplementation((_, query) => hold(query, ["secret/old-token"]));
  await user.keyboard("old{Enter}{Control>}{Shift>}c{/Shift}{/Control}");
  expect(go.Copy).not.toHaveBeenCalled();
  await arrives("old");
  expect((await screen.findByRole("row", { selected: true })).textContent).toContain("old-token");
});

// The list of vaults can take seconds, and the user goes on typing meanwhile.
test("Enter waits for the vaults, too", async () => {
  let arrive!: () => void;
  go.Vaults.mockImplementation(() => new Promise((resolve) => (arrive = () => resolve([vault("payments-prod", "Production")]))));
  go.FindVaults.mockResolvedValueOnce([]); // there are none yet
  const user = start();
  await user.type(await screen.findByRole("searchbox", { name: "Find a vault" }), "payments{Enter}");
  await later(500);
  expect(go.AllowVault).not.toHaveBeenCalled(); // "payments" could be a vault that is not listed
  await act(async () => arrive());
  expect(await screen.findByRole("tab", { name: "payments-prod" })).toBeTruthy();
});

test("Enter does not act on what is typed after it", async () => {
  let arrive!: () => void;
  go.Vaults.mockImplementation(() => new Promise((resolve) => (arrive = () => resolve([vault("payments-prod", "Production"), vault("web-prod", "Production")]))));
  const user = start();
  const search = await screen.findByRole("searchbox", { name: "Find a vault" });
  await user.type(search, "web-prod{Enter}cookie");
  await act(async () => arrive());
  await later(500);
  expect(screen.queryByRole("tab")).toBeNull();
  expect(go.AllowVault).not.toHaveBeenCalled();
  await user.clear(search);
  await user.type(search, "pay{Enter}");
  expect(await screen.findByRole("tab", { name: "payments-prod" })).toBeTruthy();
});

test("a new search or filter drops a selection that it does not show", async () => {
  const user = await open("payments-prod", "db-password");
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "t");
  expect(screen.queryByRole("region", { name: "db-password" })).toBeNull();
  await user.keyboard("{Escape}");
  await user.click(await screen.findByRole("row", { name: /^db-password/ }));
  await user.click(screen.getByRole("button", { name: "Keys 1" }));
  expect(screen.queryByRole("region", { name: "db-password" })).toBeNull();
});

// With data roles alone, Azure does not show a vault in any list.
test("a vault that is not listed can be opened by name", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  const search = screen.getByRole("searchbox", { name: "Find a vault" });
  for (const impossible of ["ab", "1password", "a--b", "has space", "x".repeat(25), "under_score"]) {
    await user.clear(search);
    await user.type(search, impossible);
    expect(screen.queryByRole("button", { name: /by name/ }), impossible).toBeNull();
  }
  await user.clear(search);
  await user.type(search, "Build-Agents");
  await user.click(await screen.findByRole("button", { name: "Open Build-Agents by name" }));
  await waitFor(() => expect(go.Items).toHaveBeenCalledWith("build-agents", Kind.Secret, ""));
  // The listed one is the same vault, whatever the case.
  await user.clear(search);
  await user.type(search, "WEB-PROD");
  await user.keyboard("{Enter}");
  expect(await screen.findByRole("tab", { name: "web-prod" })).toBeTruthy();
});

test("a vault that is not listed opens only if the user agrees", async () => {
  go.Settings.mockImplementation(async () => ({ theme: "system", clipboardSeconds: 30, pins: ["build-agents"], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" } }));
  const user = start();
  const pinned = await screen.findByRole("button", { name: "build-agents" });
  await screen.findByRole("button", { name: "payments-prod" });
  go.AllowVault.mockResolvedValueOnce(false);
  await user.click(pinned);
  await later(100);
  expect(go.AllowVault.mock.calls).toEqual([["build-agents"]]);
  expect(screen.queryByRole("tab")).toBeNull();
  go.AllowVault.mockRejectedValueOnce(trouble(Reason.Other, { message: "there is another question to answer first" }));
  await user.click(pinned);
  expect(await screen.findByText("There is another question to answer first")).toBeTruthy();
  expect(screen.queryByRole("tab")).toBeNull();
  expect(go.Items).not.toHaveBeenCalled();
  await user.click(pinned);
  expect(await screen.findByRole("tab", { name: "build-agents" })).toBeTruthy();
  // Neither a listed vault nor one that is open needs to be asked about.
  await user.click(screen.getByRole("button", { name: "payments-prod" }));
  await user.click(pinned);
  expect(go.AllowVault).toHaveBeenCalledTimes(3);
});

const address = (path: string, vault = "payments-prod") => `https://${vault}.vault.azure.net/${path}`;

/** paste puts an address into the search for vaults, as from the clipboard, and presses Enter. */
async function paste(user: ReturnType<typeof start>, text: string) {
  const search = await screen.findByRole("searchbox", { name: "Find a vault" });
  await user.clear(search);
  await user.click(search);
  await user.paste(text);
  await user.keyboard("{Enter}");
}

test("the address of a secret leads to it", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  const search = screen.getByRole("searchbox", { name: "Find a vault" });
  await user.click(search);
  await user.paste(`@Microsoft.KeyVault(SecretUri=${address("secrets/DB-password/")})`);
  expect(screen.getByRole("button", { name: "Open DB-password in payments-prod" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: "web-prod" })).toBeNull(); // Enter must not mean another vault
  await user.keyboard("{Enter}");
  expect(await screen.findByRole("region", { name: "db-password" })).toBeTruthy();
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  expect((search as HTMLInputElement).value).toBe("");
  expect(go.FindVaults).not.toHaveBeenCalled(); // an address is not a name
  expect(go.Reveal).not.toHaveBeenCalled();
  expect(go.AllowVault).not.toHaveBeenCalled(); // this one is listed
});

test("an address finds its item, whatever the open vault shows", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(screen.getByRole("button", { name: "Certificates 1" }));
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "pay");
  await paste(user, address("keys/signing"));
  expect(await screen.findByRole("region", { name: "signing" })).toBeTruthy();
  expect(rows()).toHaveLength(5);
  // The user goes on from there as from anything else.
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  expect(screen.getByRole("region", { name: "api-token" })).toBeTruthy();
  expect(screen.queryByRole("region", { name: "signing" })).toBeNull();
  await paste(user, address("keys/signing"));
  expect(await screen.findByRole("region", { name: "signing" })).toBeTruthy();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("region", { name: "signing" })).toBeNull();
});

// Copying the current value in place of the one that was asked for could go unnoticed.
test("an address with a version opens that version, and nothing before", async () => {
  let arrive!: () => void;
  const versions = go.Versions.getMockImplementation()!;
  go.Versions.mockImplementationOnce((...args) => new Promise((resolve) => (arrive = () => resolve(versions(...args)))) as never);
  const user = start();
  await paste(user, address(`secrets/db-password/${"1".repeat(32)}`));
  expect(await screen.findByRole("region", { name: "db-password" })).toBeTruthy();
  await waitFor(() => expect(go.Versions).toHaveBeenCalled());
  expect(screen.queryByRole("button", { name: "Copy value" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
  await act(async () => arrive());
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  expect(go.Copy).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", "1".repeat(32), "");
  // Another item, and back: now it is the current version again.
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  expect(go.Copy).toHaveBeenLastCalledWith("payments-prod", "db-password", "", "");
  // The same item can be open already.
  await paste(user, address(`secrets/db-password/${"1".repeat(32)}`));
  await waitFor(() => expect(within(screen.getByRole("group", { name: "Versions" })).getAllByRole("button")[1].getAttribute("aria-pressed")).toBe("true"));
});

// Its row is selected already. Selecting it once more is not turning to it anew, which would start
// its details again with the current version: Copy would then copy another value than the one of the address.
test("a click on the item of an address, and a key that stays on it, leave its details at the version of the address", async () => {
  const user = start();
  await paste(user, address(`secrets/api-token/${"1".repeat(32)}`));
  const versions = () => within(screen.getByRole("group", { name: "Versions" })).getAllByRole("button").map((b) => b.getAttribute("aria-pressed"));
  await waitFor(() => expect(versions()).toEqual(["false", "true"]));
  const loaded = go.Versions.mock.calls.length;
  const first = screen.getByRole("row", { name: /^api-token/ }); // of the list
  const still = async (how: string) => {
    await later(200); // details that start again load their versions after a moment
    expect(versions(), how).toEqual(["false", "true"]);
    expect(go.Versions.mock.calls.length, how).toBe(loaded);
    expect(first.getAttribute("aria-selected"), how).toBe("true");
  };
  await user.click(first);
  await still("a click");
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  expect(go.Copy).toHaveBeenLastCalledWith("payments-prod", "api-token", "1".repeat(32), "");
  await user.keyboard("{Shift>}");
  await user.click(first);
  await user.keyboard("{/Shift}");
  await still("Shift and a click");
  screen.getByRole("grid", { name: "Contents of payments-prod" }).focus();
  for (const key of ["{ArrowUp}", "{Home}", "{PageUp}"]) {
    await user.keyboard(key);
    await still(key);
  }
  // Several rows are something else that the user has turned to, as another item is. After them it is the current version.
  await user.keyboard("{Control>}a{/Control}");
  expect(screen.queryByRole("region", { name: "api-token" })).toBeNull();
  await user.click(first);
  await waitFor(() => expect(versions()).toEqual(["true", "false"]));
});

// The details are drawn anew when their vault comes back from behind another one. They begin with what the user
// was looking at then. That need not be what an address has led to once: Copy would copy the older value unnoticed.
test("whoever has turned from the version of an address to another one is not led back to it", async () => {
  const user = start();
  const older = "1".repeat(32);
  const versions = () => within(screen.getByRole("group", { name: "Versions" })).getAllByRole("button");
  const pressed = () => versions().map((b) => b.getAttribute("aria-pressed"));
  const details = () => within(screen.getByRole("region", { name: "api-token" }));
  const there = async () => {
    await paste(user, address(`secrets/api-token/${older}`));
    await waitFor(() => expect(pressed()).toEqual(["false", "true"]));
  };
  const awayAndBack = async () => {
    await user.click(screen.getByRole("button", { name: "web-prod" }));
    await user.click(screen.getByRole("tab", { name: "payments-prod" }));
    await screen.findByRole("group", { name: "Versions" });
    await later(200); // by now the version of an address would be found
  };
  const copied = async () => {
    await user.click(details().getByRole("button", { name: "Copy value" }));
    return go.Copy.mock.lastCall![2];
  };
  // Nobody has turned to anything yet, so it is still the version of the address.
  await there();
  await awayAndBack();
  expect(pressed()).toEqual(["false", "true"]);
  expect(await copied()).toBe(older);
  // Another version is picked.
  await user.click(versions()[0]);
  expect(pressed()).toEqual(["true", "false"]);
  await awayAndBack();
  expect(pressed()).toEqual(["true", "false"]);
  expect(await copied()).not.toBe(older);
  // A new version is added.
  await there();
  await user.click(details().getByRole("button", { name: "New version" }));
  await user.type(within(screen.getByRole("dialog")).getByLabelText("Value"), "x");
  await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Save" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await waitFor(() => expect(pressed()[1]).toBe("false"));
  await awayAndBack();
  expect(pressed()[1]).toBe("false");
  expect(await copied()).not.toBe(older);
  // The version of the address is made the current one, and the details go to that.
  await there();
  await user.click(details().getByRole("button", { name: "Make current" }));
  await waitFor(() => expect(pressed()[1]).toBe("false"));
  await awayAndBack();
  expect(pressed()[1]).toBe("false");
  expect(await copied()).not.toBe(older);
  // None of that is about the next address.
  await there();
  await awayAndBack();
  expect(pressed()).toEqual(["false", "true"]);
  expect(await copied()).toBe(older);
});

test("an address of a version that is gone says so", async () => {
  const user = start();
  await paste(user, address(`secrets/db-password/${"9".repeat(32)}`));
  expect(await screen.findByText("The version in the address is not there. This is the current one.")).toBeTruthy();
});

test("a version that cannot be looked up is not replaced by the current one", async () => {
  go.Versions.mockRejectedValue(trouble(Reason.Unreachable));
  const user = start();
  await paste(user, address(`secrets/db-password/${"1".repeat(32)}`));
  const details = await screen.findByRole("region", { name: "db-password" });
  expect(await within(details).findByRole("button", { name: "Try again" })).toBeTruthy();
  expect(within(details).queryByRole("button", { name: "Copy value" })).toBeNull();
});

test("an address of something that is not there says so", async () => {
  const user = start();
  await paste(user, address("secrets/db-passwort"));
  const text = "There is no secret called db-passwort in this vault.";
  expect(await screen.findByText(text)).toBeTruthy();
  expect(rows()).toHaveLength(5);
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  expect(screen.queryByText(text)).toBeNull();
  await paste(user, address("secrets/db-passwort"));
  expect(await screen.findByText(text)).toBeTruthy();
  await user.keyboard("{Escape}");
  expect(screen.queryByText(text)).toBeNull();
});

test("nothing is called missing that could not be listed, or not yet", async () => {
  let arrive!: () => void;
  go.Items.mockImplementation(async (name, kind) => {
    if (kind === Kind.Key) throw trouble(Reason.NoRole);
    if (kind === Kind.Secret) await new Promise<void>((resolve) => (arrive = resolve));
    return { items: contents[name].filter((i) => i.kind === kind), next: "" };
  });
  const user = start();
  await paste(user, address("secrets/db-password"));
  await waitFor(() => expect(rows()).toEqual(["pay"]));
  expect(screen.queryByText(/^There is no/)).toBeNull();
  await act(async () => arrive());
  expect(await screen.findByRole("region", { name: "db-password" })).toBeTruthy();
  await paste(user, address("keys/nothing"));
  await later(500);
  expect(screen.queryByText(/^There is no/)).toBeNull();
});

// Azure keeps a secret and a key for each certificate, and the list leaves them out.
test("the address of a certificate's secret leads to the certificate", async () => {
  contents["payments-prod"].push(item(Kind.Secret, "pay", { managed: true }));
  const user = start();
  await paste(user, address("secrets/pay"));
  expect((await screen.findByRole("row", { selected: true })).textContent).toContain("pay");
  expect(await screen.findByText("CN=pay.contoso.example")).toBeTruthy();
  expect(screen.queryByText(/^There is no/)).toBeNull();
});

test("an address in a vault that is not listed needs a yes", async () => {
  contents["build-agents"] = [item(Kind.Secret, "agent-token")];
  const user = start();
  go.AllowVault.mockResolvedValueOnce(false);
  await paste(user, address("secrets/agent-token", "build-agents"));
  await waitFor(() => expect(go.AllowVault).toHaveBeenCalledExactlyOnceWith("build-agents"));
  await later(100);
  expect(screen.queryByRole("tab")).toBeNull();
  await paste(user, address("secrets/agent-token", "build-agents"));
  expect(await screen.findByRole("region", { name: "agent-token" })).toBeTruthy();
});

test("an address counts once, not when its vault is opened again", async () => {
  const user = start();
  await paste(user, address(`secrets/db-password/${"1".repeat(32)}`));
  await screen.findByRole("region", { name: "db-password" });
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  await user.keyboard("{Delete}");
  await waitFor(() => expect(screen.queryByRole("tab")).toBeNull());
  await user.click(screen.getByRole("button", { name: "payments-prod" }));
  await screen.findByRole("row", { name: /^db-password/ });
  await later(500);
  expect(screen.queryByRole("region", { name: "db-password" })).toBeNull();
  // Pasted again, it does, and with another version too.
  await paste(user, address("secrets/db-password"));
  const details = within(await screen.findByRole("region", { name: "db-password" }));
  await user.click(await details.findByRole("button", { name: "Copy value" }));
  expect(go.Copy.mock.lastCall?.[2]).not.toBe("1".repeat(32));
});

test("the address of a vault opens it", async () => {
  const user = start();
  await paste(user, address("", "web-prod"));
  expect(await screen.findByRole("tab", { name: "web-prod", selected: true })).toBeTruthy();
  expect(screen.queryByRole("row", { selected: true })).toBeNull();
});

test("a vault is not called unlisted before the list is there", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents", "web-prod"] });
  let answer!: () => void;
  go.Vaults.mockImplementation(() => new Promise((resolve) => (answer = () => resolve([vault("web-prod", "Production")]))));
  const user = start();
  for (const name of ["build-agents", "web-prod"]) {
    await user.click(await screen.findByRole("button", { name }));
    await screen.findByRole("tab", { name });
  }
  expect(screen.queryByText(/^Opened by name/)).toBeNull();
  await act(async () => answer());
  expect(screen.getByText(/^Opened by name/).closest("section")!.getAttribute("aria-label")).toBe("build-agents");
});

test("a list of vaults that fails says why and can be tried again", async () => {
  go.Vaults.mockRejectedValueOnce(trouble(Reason.Unreachable))
    .mockReturnValueOnce(new Promise(() => {}))
    .mockImplementationOnce(() => new Promise((resolve) => setTimeout(() => resolve([vault("payments-prod", "Production")]), 200)));
  const user = start();
  expect(await screen.findByText("No answer from Azure")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Try again" }));
  await later(100);
  await user.click(screen.getByRole("button", { name: "Try again" })); // it takes too long for some
  await later(100);
  expect(cancelled).toEqual(["Vaults"]);
  expect(screen.queryByText(/cancelled/i)).toBeNull();
  expect(await screen.findByRole("button", { name: "payments-prod" })).toBeTruthy();
});

test("a vault shows every kind, and marks what is unusual", async () => {
  await open("payments-prod");
  await waitFor(() => expect(rows()).toEqual(["api-token", "db-password", "old-token Disabled", "pay", "signing"]));
  const names = screen.getAllByRole("row").map((r) => r.textContent);
  expect(names[1]).toContain("Expires in 9 days");
  for (const [name, count] of [["Secrets", 3], ["Keys", 1], ["Certificates", 1], ["All", 5]]) {
    expect(screen.getByRole("button", { name: `${name} ${count}` })).toBeTruthy();
  }
});

test("items can be used before the last page has arrived", async () => {
  let last!: () => void;
  go.Items.mockImplementation(async (_, kind, next) => {
    if (kind !== Kind.Secret) return { items: null, next: "" };
    if (next === "") return { items: [item(kind, "first")], next: "2" };
    await new Promise<void>((resolve) => (last = resolve));
    return { items: [item(kind, "second")], next: "" };
  });
  await open("payments-prod");
  await waitFor(() => expect(rows()).toEqual(["first"]));
  last();
  await waitFor(() => expect(rows()).toEqual(["first", "second"]));
  expect(go.Items.mock.calls.filter((c) => c[1] === Kind.Secret).map((c) => c[2])).toEqual(["", "2"]);
});

test("a list that is still loading does not look complete", async () => {
  let arrive!: () => void;
  const rest = new Promise<void>((resolve) => (arrive = resolve));
  go.Items.mockImplementation(async (_, kind, next) => {
    if (kind === Kind.Secret && !next) return { items: [item(kind, "first")], next: "2" };
    await rest;
    return { items: kind === Kind.Secret ? [item(kind, "second")] : null, next: "" };
  });
  await open("payments-prod");
  await waitFor(() => expect(rows()).toEqual(["first"]));
  const counts = () => within(screen.getByRole("group", { name: "Kind" })).getAllByRole("button").map((b) => b.textContent);
  expect(counts()).toEqual(["All 1…", "Secrets 1…", "Keys …", "Certificates …"]);
  expect(screen.getByRole("grid").getAttribute("aria-rowcount")).toBe("-1"); // nobody knows yet
  await act(async () => arrive());
  await waitFor(() => expect(counts()).toEqual(["All 2", "Secrets 2", "Keys 0", "Certificates 0"]));
  expect(screen.getByRole("grid").getAttribute("aria-rowcount")).toBe("3");
});

test("a page that fails is not passed off as the end of the list", async () => {
  go.Items.mockImplementation(async (_, kind, next) => {
    if (kind !== Kind.Secret) return { items: null, next: "" };
    if (next === "") return { items: [item(kind, "first")], next: "2" };
    throw trouble(Reason.Throttled);
  });
  await open("payments-prod");
  await waitFor(() => expect(rows()).toEqual(["first"]));
  expect(await screen.findByText(/Secrets are incomplete/)).toBeTruthy();
});

test("trying again adds to what there is of a list, and takes nothing away", async () => {
  let last = 2;
  let answer = (): void => {};
  go.Items.mockImplementation(async (_, kind, next) => {
    if (kind !== Kind.Secret) return { items: null, next: "" };
    const page = Number(next || 1);
    if (last > 2) await new Promise<void>((resolve) => (answer = resolve));
    if (page > last) throw trouble(Reason.Throttled);
    return { items: [item(kind, `on-page-${page}`)], next: `${page + 1}` };
  });
  const user = await open("payments-prod");
  await screen.findByText(/Secrets are incomplete/);
  expect(rows()).toEqual(["on-page-1", "on-page-2"]);
  last = 9;
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(rows()).toEqual(["on-page-1", "on-page-2"]);
  for (const now of [2, 2, 3]) {
    await act(async () => answer());
    expect(rows()).toHaveLength(now);
  }
});

test("one kind without access does not hide the others", async () => {
  go.Items.mockImplementation(async (name, kind) => {
    if (kind !== Kind.Secret) throw trouble(Reason.NoRole);
    return { items: contents[name].filter((i) => i.kind === kind), next: "" };
  });
  await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(3));
  expect(screen.getByText(/Keys and certificates are missing/)).toBeTruthy();
});

test.each([
  ["Secrets", Kind.Secret, "Key Vault Secrets User, or Key Vault Reader if you only need the names"],
  ["Keys", Kind.Key, "Key Vault Reader"],
  ["Certificates", Kind.Certificate, "Key Vault Reader"],
])("the role for %s", async (name, missing, role) => {
  go.Items.mockImplementation(async (vault, kind) => {
    if (kind === missing) throw trouble(Reason.NoRole);
    return { items: contents[vault].filter((i) => i.kind === kind), next: "" };
  });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name }));
  expect(screen.getByRole("alert").textContent).toContain(`Ask someone who manages it for the role ${role}. A new role`);
});

test("a vault that shows nothing asks for the role for secrets", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await open("payments-prod");
  expect((await screen.findByRole("alert")).textContent).toContain("for the role Key Vault Secrets User, or Key Vault Reader if you only need the names.");
});

test("a vault without any access explains it once", async () => {
  go.Items.mockRejectedValue(trouble(Reason.Firewall, { address: "203.0.113.7" }));
  await open("payments-prod");
  expect(await screen.findByText(/203\.0\.113\.7/)).toBeTruthy();
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(screen.queryByRole("searchbox", { name: "Find in payments-prod" })).toBeNull(); // there is nothing to find
});

test("an empty vault is not an error", async () => {
  await open("sandbox");
  const message = await screen.findByText("This vault is empty");
  expect(screen.queryByRole("alert")).toBeNull();
  // Screen readers only find in a grid what is in a cell of a row.
  expect(message.closest("[role=grid] > [role=row] > [role=gridcell]")).toBeTruthy();
});

test("a certificate's own secret and key are not shown twice", async () => {
  contents["payments-prod"].push(item(Kind.Secret, "pay", { managed: true }), item(Kind.Key, "pay", { managed: true }), item(Kind.Secret, "orphan", { managed: true }));
  await open("payments-prod");
  await waitFor(() => expect(rows()).toContain("orphan"));
  expect(rows().filter((name) => name === "pay")).toHaveLength(1);
});

test("searching in a vault", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "token");
  await waitFor(() => expect(rows()).toEqual(["api-token", "old-token Disabled"]));
  expect(go.FindItems).toHaveBeenLastCalledWith("payments-prod", "token", { regex: false, caseSensitive: false });
  expect(go.FindItems.mock.calls.length).toBeLessThan(5); // not at every key
  // Screen readers read this out while the user is still typing.
  const status = () => within(screen.getByRole("tabpanel")).getByRole("status").textContent;
  expect(status()).toBe("2 found");
  let answer!: () => void;
  go.FindItems.mockImplementationOnce(() => new Promise((resolve) => (answer = () => resolve(["secret/api-token"]))));
  const box = screen.getByRole("searchbox", { name: "Find in payments-prod" });
  await user.type(box, "s{Enter}");
  await later(100);
  expect(status()).toBe(""); // that was the answer to something else
  await user.type(box, "{Backspace}");
  await act(async () => answer());
  await waitFor(() => expect(status()).toBe("2 found"));
  expect(document.activeElement).toBe(box); // Enter was about something else

  go.FindItems.mockRejectedValue(trouble(Reason.Other, { message: "missing closing )" }));
  await user.click(screen.getByRole("button", { name: "Regular expression" }));
  expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find in payments-prod" }));
  await waitFor(() => expect(status()).toBe("Missing closing )"));
  expect(rows()).toHaveLength(2);

  go.FindItems.mockResolvedValue([]);
  await user.click(screen.getByRole("button", { name: "Match case" }));
  await waitFor(() => expect(go.FindItems).toHaveBeenLastCalledWith("payments-prod", "token", { regex: true, caseSensitive: true }));
  const clear = await screen.findByRole("button", { name: "Clear search" });
  expect(status()).toBe("Nothing found");
  await user.click(clear);
  await waitFor(() => expect(rows()).toHaveLength(5));
  expect(status()).toBe("");
});

test("an answer that comes late does not replace a newer one", async () => {
  const answers: Record<string, () => void> = {};
  go.FindItems.mockImplementation((_, query) => new Promise((resolve) => (answers[query] = () => resolve([query === "a" ? "secret/api-token" : "secret/db-password"]))));
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  const box = screen.getByRole("searchbox", { name: "Find in payments-prod" });
  for (const letter of "ab") {
    await user.type(box, letter);
    await later(100);
  }
  await act(async () => answers.ab());
  expect(rows()).toEqual(["db-password"]);
  await act(async () => answers.a());
  expect(rows()).toEqual(["db-password"]);
});

// On a busy computer, the rest of React's work comes noticeably later.
test("a table that has just gone away is not measured", async () => {
  const measured = new Set<() => void>();
  const before = globalThis.ResizeObserver;
  onTestFinished(() => void (globalThis.ResizeObserver = before));
  globalThis.ResizeObserver = function (measure: () => void) {
    return { observe: () => measured.add(measure), disconnect: () => measured.delete(measure) };
  } as unknown as typeof ResizeObserver;
  go.Items.mockImplementation(() => new Promise((_, fail) => setTimeout(fail, 100, trouble(Reason.Firewall))));
  await open("payments-prod");
  expect(measured.size).toBe(1);
  const left: number[] = [];
  const look = new MutationObserver(() => screen.queryByRole("grid") || left.push(measured.size));
  look.observe(document.body, { subtree: true, childList: true });
  await waitFor(() => expect(screen.queryByRole("grid")).toBeNull());
  look.disconnect();
  expect(left[0]).toBe(0);
});

test("items that arrive during a search are searched as well", async () => {
  let last!: () => void;
  go.Items.mockImplementation(async (_, kind, next) => {
    if (kind !== Kind.Secret) return { items: null, next: "" };
    if (next === "") return { items: [item(kind, "db-a"), item(kind, "other")], next: "2" };
    await new Promise<void>((resolve) => (last = resolve));
    return { items: [item(kind, "db-b")], next: "" };
  });
  const user = await open("payments-prod");
  go.FindItems.mockResolvedValue(["secret/db-a"]);
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "db");
  await waitFor(() => expect(rows()).toEqual(["db-a"]));
  go.FindItems.mockResolvedValue(["secret/db-a", "secret/db-b"]);
  last();
  await waitFor(() => expect(rows()).toEqual(["db-a", "db-b"]));
});

test("a search is answered while pages keep arriving", async () => {
  let more = true;
  go.Items.mockImplementation(async (_, kind, next) => {
    if (kind !== Kind.Secret) return { items: null, next: "" };
    await new Promise((resolve) => setTimeout(resolve, 20));
    return { items: [item(kind, `db-${next || 0}`)], next: more ? `${Number(next) + 1}` : "" };
  });
  const user = await open("payments-prod");
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "db-1");
  await waitFor(() => expect(go.FindItems).toHaveBeenCalled());
  more = false;
});

test("Escape clears the vault search and leaves the open item alone", async () => {
  const user = await open("payments-prod", "db-password");
  const search = screen.getByRole<HTMLInputElement>("searchbox", { name: "Find a vault" });
  await user.type(search, "web{Escape}");
  expect(search.value).toBe("");
  expect(screen.getByRole("region", { name: "db-password" })).toBeTruthy();
});

test("sorting by a column, and back", async () => {
  contents["payments-prod"] = [item(Kind.Secret, "b", { updated: days(-1) }), item(Kind.Secret, "a", { updated: days(-3) }), item(Kind.Secret, "c", { updated: days(-2) })];
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toEqual(["a", "b", "c"]));
  expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Name", "Expires", "Updated", "Actions"]);
  const updated = screen.getByRole("columnheader", { name: "Updated" });
  await user.click(within(updated).getByRole("button"));
  expect(rows()).toEqual(["b", "c", "a"]); // the newest change first
  expect(updated.getAttribute("aria-sort")).toBe("descending");
  await user.click(within(updated).getByRole("button"));
  expect(rows()).toEqual(["a", "c", "b"]);

  within(updated).getByRole("button").blur();
  screen.getByRole("grid").focus();
  await user.tab();
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Name" }));
  await user.keyboard("{Enter}");
  expect(rows()).toEqual(["a", "b", "c"]);
});

/** pages answers with the first items at once, and with the rest later. */
const pages = (first: string[], rest: string[]) => {
  let arrive!: () => void;
  const made = (names: string[]) => names.map((name) => item(Kind.Secret, name));
  go.Items.mockImplementation(async (_, kind, next) => {
    if (kind !== Kind.Secret) return { items: null, next: "" };
    if (next === "") return { items: made(first), next: "2" };
    await new Promise<void>((resolve) => (arrive = resolve));
    return { items: made(rest), next: "" };
  });
  return () => act(async () => arrive());
};
const many = (prefix: string, n: number) => Array.from({ length: n }, (_, i) => `${prefix}${String(i).padStart(3, "0")}`);
const height = 32;

// What slides away under the pointer gets clicked, and copied.
test("items that arrive do not push away what the user is looking at", async () => {
  const rest = pages(many("m", 100), [...many("a", 10), ...many("z", 10)]);
  const user = await open("payments-prod");
  const grid = screen.getByRole("grid");
  await user.click(await screen.findByRole("row", { name: /^m003/ }));
  await user.unhover(screen.getByRole("row", { name: /^m003/ }));
  await rest();
  await screen.findByRole("button", { name: "All 120" });
  expect(grid.scrollTop).toBe(10 * height);
  expect(screen.getByRole("row", { selected: true }).getAttribute("aria-rowindex")).toBe("15");
});

test("items that arrive leave the row under the pointer there", async () => {
  const rest = pages(many("m", 100), many("a", 10));
  const user = await open("payments-prod");
  await user.hover(await screen.findByRole("row", { name: /^m003/ }));
  await rest();
  await screen.findByRole("button", { name: "All 110" });
  expect(screen.getByRole("grid").scrollTop).toBe(10 * height);
});

test("items that arrive leave the list where it was scrolled to, or at its start", async () => {
  const rest = pages(many("m", 100), many("a", 10));
  await open("payments-prod");
  const grid = screen.getByRole("grid");
  await screen.findByRole("row", { name: /^m003/ });
  grid.scrollTop = 50 * height + 7;
  await rest();
  await screen.findByRole("button", { name: "All 110" });
  expect(grid.scrollTop).toBe(60 * height + 7);
});

test("items that arrive leave the list there even if something further up is selected", async () => {
  const rest = pages(many("m", 100), many("m020-", 10)); // between that and what is in view
  const user = await open("payments-prod");
  const grid = screen.getByRole("grid");
  const row = await screen.findByRole("row", { name: /^m003/ });
  await user.click(row);
  await user.unhover(row);
  grid.scrollTop = 50 * height;
  await rest();
  await screen.findByRole("button", { name: "All 110" });
  expect(grid.scrollTop).toBe(60 * height);
});

test("items that arrive at the start of the list are seen there", async () => {
  const rest = pages(many("m", 100), many("a", 10));
  const user = await open("payments-prod");
  const row = await screen.findByRole("row", { name: /^m003/ });
  await user.hover(row); // on the way to somewhere else
  await user.unhover(row);
  await rest();
  await screen.findByRole("button", { name: "All 110" });
  expect(screen.getByRole("grid").scrollTop).toBe(0);
});

test("a new search, kind or order starts at the top, or at what is selected", async () => {
  contents["payments-prod"] = [...many("m", 100).map((name) => item(Kind.Secret, name)), item(Kind.Key, "signing")];
  const user = await open("payments-prod");
  const grid = screen.getByRole("grid");
  await screen.findByRole("button", { name: "All 101" });
  const down = () => (grid.scrollTop = 50 * height);
  down();
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "m");
  expect(grid.scrollTop).toBe(0);
  down();
  await user.click(screen.getByRole("button", { name: "Secrets 100" }));
  expect(grid.scrollTop).toBe(0);
  down();
  await user.click(screen.getByRole("button", { name: "Name" }));
  expect(grid.scrollTop).toBe(0);
  await user.click(screen.getByRole("row", { name: /^m099/ })); // now the first one
  await user.click(screen.getByRole("button", { name: "Name" }));
  const top = 99 * height - grid.scrollTop;
  expect(top).toBeGreaterThan(0);
  expect(top).toBeLessThanOrEqual(800 - 2 * height); // of the 800 that the table has here

  // The keyboard starts over, too. It went on from m099 before.
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "Name" }));
  grid.focus();
  await user.keyboard("{ArrowDown}");
  expect(screen.getByRole("row", { selected: true }).getAttribute("aria-rowindex")).toBe("2");
});

test("a large vault stays quick, and the keyboard reaches all of it", async () => {
  contents["payments-prod"] = Array.from({ length: 5000 }, (_, i) => item(Kind.Secret, `secret-${String(i).padStart(4, "0")}`));
  const user = await open("payments-prod");
  await screen.findByRole("button", { name: "All 5,000" });
  expect(rows().length).toBeLessThan(80);
  const grid = screen.getByRole("grid");
  expect(grid.getAttribute("aria-rowcount")).toBe("5001");
  await user.click(screen.getByRole("searchbox", { name: "Find in payments-prod" }));
  await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}");
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("secret-0002");
  await user.keyboard("{End}");
  expect(await screen.findByRole("region", { name: "secret-4999" })).toBeTruthy();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("region", { name: "secret-4999" })).toBeNull();
});

// Holding an arrow key down must not send Azure a request for every row.
test("details are only loaded for items that stay selected", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  await user.click(screen.getByRole("searchbox", { name: "Find in payments-prod" }));
  await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}");
  await later(1000);
  expect(go.Versions.mock.calls).toEqual([["payments-prod", Kind.Secret, "old-token"]]);
});

test("refreshing drops what is under way and keeps the list until the new one is there", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  let answer!: () => void;
  go.Items.mockImplementation(async (_, kind) => {
    if (kind === Kind.Secret) await new Promise<void>((resolve) => (answer = resolve));
    return { items: kind === Kind.Secret ? [item(kind, "new")] : null, next: "" };
  });
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(rows()).toEqual(["api-token", "db-password", "old-token Disabled"]));
  await user.keyboard("{F5}");
  expect(cancelled.filter((c) => c === "Items")).toHaveLength(1);
  answer();
  await waitFor(() => expect(rows()).toEqual(["new"]));
});

test("refreshing a list that has grown keeps the user's place", async () => {
  const made = (name: string) => item(Kind.Secret, name, { created: "2026-01-02T03:04:05Z", updated: "2026-01-02T03:04:05Z" });
  contents["payments-prod"] = [made("zeta")];
  let pages = [["m1", "m2"], ["zeta"]];
  let last = Promise.resolve();
  go.Items.mockImplementation(async (_, kind, next) => {
    if (kind !== Kind.Secret) return { items: null, next: "" };
    const at = Number(next);
    if (at === pages.length - 1) await last;
    return { items: pages[at].map(made), next: at === pages.length - 1 ? "" : `${at + 1}` };
  });
  const user = await open("payments-prod", "zeta");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  await screen.findByText("value of zeta");
  pages = [["m1", "m2"], ["n1", "n2"], ["zeta"]];
  let arrive!: () => void;
  last = new Promise((resolve) => (arrive = resolve));
  await user.keyboard("{F5}");
  await later(500);
  expect(rows()).toEqual(["m1", "m2", "zeta"]);
  expect(screen.getByText("value of zeta")).toBeTruthy();
  await act(async () => arrive());
  await waitFor(() => expect(rows()).toEqual(["m1", "m2", "n1", "n2", "zeta"]));
  expect(screen.getByText("value of zeta")).toBeTruthy();
});

test("opening a vault goes there, also if it is open already", async () => {
  const user = await open("payments-prod");
  act(() => screen.getByRole("grid").focus());
  await user.keyboard("{Control>}k{/Control}payments{Enter}");
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find in payments-prod" })));
  go.Items.mockRejectedValue(trouble(Reason.NoRole)); // and then there is nothing to find
  for (const time of ["first", "second"]) {
    await user.keyboard("{Control>}k{/Control}web{Enter}");
    await screen.findByText("You don't have access to this");
    const vault = within(screen.getByRole("tabpanel", { name: "web-prod" }));
    await waitFor(() => expect(document.activeElement, time).toBe(vault.getByRole("button", { name: "Refresh" })));
  }
});

// A lost focus leaves people without a mouse at the start of the window.
test("the keyboard goes on nearby when what it was on goes away", async () => {
  const user = await open("payments-prod", "db-password");
  const in_ = (vault: string) => within(screen.getByRole("tabpanel", { name: vault }));
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  act(() => screen.getByText("value of db-password").focus());
  await later(31_000); // it hides by itself
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Copy value" }));

  go.FindItems.mockResolvedValue([]);
  const search = screen.getByRole("searchbox", { name: "Find in payments-prod" });
  await user.type(search, "nothing like it");
  const clear = await screen.findByRole("button", { name: "Clear search" });
  act(() => clear.focus());
  await user.keyboard("{Enter}");
  expect(document.activeElement).toBe(search);

  // The vault has nothing to search in, and then there is nothing to try again.
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{Control>}k{/Control}web{Enter}");
  await screen.findByText("You don't have access to this");
  expect(document.activeElement).toBe(in_("web-prod").getByRole("button", { name: "Refresh" }));
  let fail!: () => void;
  const answer = new Promise<never>((_, reject) => (fail = () => reject(trouble(Reason.NoRole))));
  go.Items.mockReturnValue(answer);
  act(() => screen.getByRole("button", { name: "Try again" }).focus());
  await user.keyboard("{Enter}");
  expect(screen.queryByText("You don't have access to this")).toBeNull();
  expect(document.activeElement).toBe(in_("web-prod").getByRole("grid"));
  await act(async () => fail());
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Try again" })); // and once more

  // Somebody who clicks next to everything has not lost anything.
  await user.click(in_("web-prod").getByRole("heading", { name: "web-prod" }));
  expect(document.activeElement).toBe(document.body);
  await act(async () => document.body.append(document.createElement("i"))); // something else changes
  expect(document.activeElement).toBe(document.body);
});

test("the keyboard stays in the vault when its search goes away", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{Control>}f{/Control}{F5}");
  await screen.findByText("You don't have access to this");
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Refresh" }));
});

test("what Enter has done once does not happen again", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  await user.keyboard("{Enter}");
  expect(document.activeElement).toBe(screen.getByRole("grid"));
  await user.keyboard("{Control>}f{/Control}{F5}");
  await later(500);
  expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find in payments-prod" }));
});

// On macOS, a click does not give the keyboard to a button.
test("the keyboard goes on near a button that was clicked", async () => {
  await open("payments-prod", "db-password");
  const close = await screen.findByRole("button", { name: "Close details" });
  act(() => (document.activeElement as HTMLElement).blur());
  fireEvent.pointerDown(close);
  fireEvent.click(close);
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("grid")));
});

test("what goes away behind a dialog does not take the keyboard out of it", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  act(() => screen.getByRole("button", { name: "Clear now" }).focus());
  await user.keyboard("{Control>},{/Control}");
  const done = await screen.findByRole("button", { name: "Done" });
  act(() => done.focus()); // browsers do this by themselves
  go.OnClipboard.mockResolvedValue(false);
  await later(1100);
  expect(screen.queryByRole("button", { name: "Clear now" })).toBeNull();
  expect(document.activeElement).toBe(done);
});

test("the keyboard goes back to where a dialog was opened, or near that", async () => {
  go.Items.mockRejectedValue(trouble(Reason.SignIn, { signIn: "again" }));
  const user = await open("web-prod");
  const signIn = await screen.findByRole("button", { name: "Sign in" });
  act(() => signIn.focus());
  let answer!: () => void;
  go.SignIn.mockImplementation(() => new Promise((resolve) => (answer = () => resolve(next(ada)))));
  await user.keyboard("{Enter}");
  const cancel = await screen.findByRole("button", { name: "Cancel" });
  act(() => cancel.focus()); // browsers do this by themselves
  await act(async () => document.body.append(document.createElement("i")));
  expect(document.activeElement).toBe(cancel);
  go.Items.mockReturnValue(new Promise(() => {}));
  await act(async () => answer());
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getByRole("tabpanel", { name: "web-prod" }).contains(document.activeElement)).toBe(true);
});

test("tabs can be used and closed with the keyboard alone", async () => {
  const user = await open("payments-prod");
  for (const name of ["web-prod", "sandbox"]) await user.click(screen.getByRole("button", { name }));
  const tab = (name: string) => screen.getByRole("tab", { name });
  act(() => tab("sandbox").focus());
  await user.keyboard("{ArrowRight}");
  expect(document.activeElement).toBe(tab("payments-prod"));
  expect(tab("sandbox").getAttribute("aria-selected")).toBe("true"); // looking for one does not open them all
  await user.keyboard("{ArrowLeft}{ArrowLeft}");
  expect(document.activeElement).toBe(tab("web-prod"));
  await user.keyboard("{Delete}");
  expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual(["payments-prod", "sandbox"]);
  expect(document.activeElement).toBe(tab("sandbox"));
  await user.keyboard("{Home}{Enter}");
  expect(tab("payments-prod").getAttribute("aria-selected")).toBe("true");
  // Tab passes all of them in one go, and screen readers hear of nothing else there.
  expect(screen.getAllByRole("tab").map((t) => t.tabIndex)).toEqual([0, -1]);
  expect(within(screen.getByRole("tablist")).queryAllByRole("button")).toEqual([]);
});

// What e.key says depends on the script that the keyboard types.
test("shortcuts work with every keyboard layout", async () => {
  await open("payments-prod", "db-password");
  await screen.findByRole("button", { name: "Copy value" });
  const press = (key: string, code: string, more = {}) => fireEvent.keyDown(document.body, { key, code, ctrlKey: true, ...more });
  press("С", "KeyC", { shiftKey: true }); // a Cyrillic letter
  expect(go.Copy).toHaveBeenCalledTimes(1);
  press("C", "KeyI", { shiftKey: true }); // where Dvorak has it
  expect(go.Copy).toHaveBeenCalledTimes(2);
  press("J", "KeyC", { shiftKey: true });
  expect(go.Copy).toHaveBeenCalledTimes(2);
  press("б", "Comma");
  expect(await screen.findByRole("dialog", { name: "Settings" })).toBeTruthy();
});

test("closing something hands the keyboard on", async () => {
  const user = await open("payments-prod", "db-password");
  const grid = screen.getByRole("grid");
  await user.click(await screen.findByRole("button", { name: "Close details" }));
  expect(document.activeElement).toBe(grid);
  await user.keyboard("{ArrowDown}"); // goes on from there: after db-password comes old-token
  const details = await screen.findByRole("region", { name: "old-token" });
  within(details).getByRole("button", { name: "Show value" }).focus();
  await user.keyboard("{Escape}");
  expect(document.activeElement).toBe(grid);

  const search = screen.getByRole("searchbox", { name: "Find in payments-prod" });
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  search.focus();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("region", { name: "db-password" })).toBeNull();
  expect(document.activeElement).toBe(search); // nothing was lost here

  await user.click(screen.getByRole("button", { name: "Copy db-password" }));
  for (const button of ["Clear now", "Dismiss"]) {
    go.Copy.mockResolvedValue(0); // the next one stays
    const clear = await screen.findByRole("button", { name: button });
    grid.focus();
    clear.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(screen.queryByRole("button", { name: button })).toBeNull());
    expect(document.activeElement, button).toBe(grid);
    await user.click(screen.getByRole("button", { name: "Copy db-password" }));
  }
  // But it does not take the keyboard from what the user has turned to since.
  await user.click(await screen.findByRole("button", { name: "Dismiss" }));
  go.Copy.mockResolvedValue(30);
  await user.click(screen.getByRole("button", { name: "Copy db-password" }));
  (await screen.findByRole("button", { name: "Clear now" })).focus();
  search.focus();
  go.OnClipboard.mockResolvedValue(false);
  await later(1100);
  expect(screen.queryByRole("button", { name: "Clear now" })).toBeNull();
  expect(document.activeElement).toBe(search);

  await user.keyboard("{Control>}w{/Control}");
  expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find a vault" }));
});

test("closing a tab goes to its neighbour and stops its calls", async () => {
  const user = await open("payments-prod");
  go.Items.mockReturnValue(new Promise(() => {}));
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  expect(await screen.findByRole("tab", { name: "web-prod", selected: true })).toBeTruthy();
  await user.keyboard("{Control>}w{/Control}");
  expect(screen.getByRole("tab", { name: "payments-prod", selected: true })).toBeTruthy();
  expect(cancelled.filter((c) => c === "Items")).toHaveLength(3);
  await user.click(screen.getByTitle(/^Close payments-prod/));
  expect(screen.queryByRole("tab")).toBeNull();
  await user.click(screen.getByRole("button", { name: "sandbox" }));
  const tab = await screen.findByRole("tab", { name: "sandbox" });
  fireEvent(tab, new MouseEvent("auxclick", { button: 2, bubbles: true }));
  expect(screen.getByRole("tab")).toBe(tab);
  fireEvent(tab, new MouseEvent("auxclick", { button: 1, bubbles: true })); // the middle one
  expect(screen.queryByRole("tab")).toBeNull();
});

/** slow opens a pinned vault and asks for a vault, payments-prod if nothing else is given, before Azure has listed the vaults. It returns the user, and what has the list arrive. */
const slow = async (ask = "payments") => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  const listed = go.Vaults.getMockImplementation()!;
  let arrive!: () => void;
  go.Vaults.mockImplementation(() => new Promise((resolve) => (arrive = () => resolve(listed()))));
  const user = start();
  await user.click(await screen.findByRole("button", { name: "build-agents" }));
  // The vault takes the keyboard once it is in view, a moment later. What is typed before that follows it there.
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find in build-agents" })));
  await user.type(screen.getByRole("searchbox", { name: "Find a vault" }), `${ask}{Enter}`);
  await later(100);
  return { user, arrive: () => act(async () => arrive()) };
};

/** secret starts a new secret in the pinned vault and returns its dialog. */
const secret = async (user: ReturnType<typeof start>) => {
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  const box = () => within(screen.getByRole("dialog", { name: "New secret in build-agents" }));
  await user.type(box().getByLabelText("Name"), "smtp-login");
  await user.type(box().getByLabelText("Value"), "hunter2");
  return box;
};

// The list of vaults can take seconds, and by then somebody may be typing in
// the vault that is open. A dialog only lives while its vault is in view.
test("a vault that opens late leaves alone what is typed into a dialog", async () => {
  const { user, arrive } = await slow();
  const box = await secret(user);
  await arrive();
  const tab = await screen.findByRole("tab", { name: "payments-prod, not looked at yet" });
  expect(["Name", "Value"].map((label) => box().getByLabelText<HTMLInputElement>(label).value)).toEqual(["smtp-login", "hunter2"]);
  // It has its tab, and waits there.
  expect(tab.getAttribute("aria-selected")).toBe("false");
  expect(screen.getByRole("tab", { name: "build-agents" }).getAttribute("aria-selected")).toBe("true");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await user.click(tab);
  await waitFor(() => expect(rows()).toHaveLength(5));
});

// The page would give up its call. That cuts Go's work, and nobody hears whether Azure has made the change.
test("a vault that opens late does not cut a change that is on its way", async () => {
  const { user, arrive } = await slow();
  const box = await secret(user);
  let answer!: () => void;
  go.SaveSecret.mockImplementationOnce(() => new Promise((resolve) => (answer = () => resolve(item(Kind.Secret, "smtp-login")))));
  await user.click(box().getByRole("button", { name: "Create" }));
  await arrive();
  await screen.findByRole("tab", { name: "payments-prod, not looked at yet" });
  expect(cancelled).not.toContain("SaveSecret");
  expect(box().getByRole("status").textContent).toBe("Saving…");
  contents["build-agents"] = [item(Kind.Secret, "smtp-login")];
  await act(async () => answer());
  // The user is still where the secret went, and sees it.
  expect(screen.queryByRole("dialog")).toBeNull();
  expect((await screen.findByRole("row", { name: /^smtp-login/ })).getAttribute("aria-selected")).toBe("true");
  expect(screen.getByText("smtp-login was saved")).toBeTruthy();
});

// So can a vault that Azure does not list, which opens when Go has heard a yes.
test.each([
  ["a new secret", "New secret", "New secret in payments-prod"],
  ["a new version", "New version", "New version of db-password"],
  ["an edit", "Edit", "Edit db-password"],
  ["the list of deleted items", "Deleted items", "Deleted items in payments-prod"],
  ["how the vault is protected", "How payments-prod is protected", "How payments-prod is protected"],
  ["the choice of columns", "Choose columns", "Columns"],
])("%s stays open when another vault opens meanwhile", async (_, button, title) => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)));
  const user = await open("payments-prod", "db-password");
  await user.click(screen.getByRole("button", { name: "build-agents" }));
  const opens = await screen.findByRole("button", { name: button });
  await waitFor(() => expect(opens.getAttribute("aria-disabled")).not.toBe("true")); // an edit has to know the version
  await user.click(opens);
  expect(screen.getByRole("dialog", { name: title })).toBeTruthy();
  await act(async () => allow(true));
  expect(screen.getByRole("dialog", { name: title })).toBeTruthy();
  expect(screen.getByRole("tab", { name: "build-agents, not looked at yet" }).getAttribute("aria-selected")).toBe("false");
  // Each of them says what has happened behind it.
  expect(within(screen.getByRole("dialog", { name: title })).getByText("build-agents is open in its tab.")).toBeTruthy();
});

// The settings, the tenants and the look inside all vaults are no vault's, so nothing of theirs goes away with a
// vault. One that opens late is in view behind them, and that is where the user finds it afterwards. It only
// has to leave the keyboard where the user is.
test.each([
  ["the settings", "Settings", "Settings", "combobox", "Clear a copied secret after"],
  ["the choice of tenants", "Contoso (contoso.com)", "Change the tenant", "button", "Cancel"],
  ["the look inside all vaults", "Look inside all vaults", "Look inside all vaults", "searchbox", "Find in all vaults"],
])("a vault that opens late leaves %s open, and the keyboard there", async (_, button, title, role, name) => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)));
  const user = await open("payments-prod");
  await user.click(screen.getByRole("button", { name: "build-agents" }));
  await user.click(screen.getByRole("button", { name: button }));
  const dialog = await screen.findByRole<HTMLDialogElement>("dialog", { name: title });
  const used = within(dialog).getByRole(role, { name });
  used.focus();
  if (role === "searchbox") await user.keyboard("tok");
  await act(async () => allow(true));
  expect(screen.getByRole("dialog", { name: title })).toBe(dialog);
  expect(dialog.open).toBe(true);
  expect(document.activeElement).toBe(used);
  if (role === "searchbox") {
    await user.keyboard("en");
    expect(used).toHaveProperty("value", "token");
  }
  // The dialog covers the window, so nothing was in view that the vault could take the place of.
  expect(screen.getByRole("tab", { name: "build-agents" }).getAttribute("aria-selected")).toBe("true");
  expect(await screen.findByRole("searchbox", { name: "Find in build-agents" })).toBeTruthy();
});

// Without a dialog it is what the user has asked for and waits for, and gets the keyboard as ever.
test("a vault that opens late gets the keyboard when no dialog is open", async () => {
  const { arrive } = await slow();
  await arrive();
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find in payments-prod" })));
});

// A dialog covers the rest of the window, and a screen reader hears nothing
// from what is covered. So the dialog says it, and the tab shows it.
test("a vault that opens late says so in the open dialog, and its tab is marked until somebody looks", async () => {
  const { user, arrive } = await slow();
  const box = await secret(user);
  expect(box().queryByText(/is open in its tab/)).toBeNull();
  const moved = vi.spyOn(Element.prototype, "scrollIntoView").mockClear(); // an earlier test may have left its own, with its calls
  onTestFinished(() => moved.mockRestore());
  await arrive();
  const said = await box().findByText("payments-prod is open in its tab.");
  expect(said.closest("[aria-live]")?.getAttribute("aria-live")).toBe("polite");
  const tab = screen.getByRole("tab", { name: "payments-prod, not looked at yet" });
  expect(tab.parentElement!.dataset.unseen).toBe("true");
  // Only that one, and nothing has moved under the dialog.
  expect(screen.getByRole("tab", { name: "build-agents" }).parentElement!.dataset.unseen).toBe("false");
  expect(moved).not.toHaveBeenCalled();
  expect(box().getByLabelText("Value")).toBe(document.activeElement);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(tab.parentElement!.dataset.unseen).toBe("true"); // nobody has looked yet
  await user.click(tab);
  expect(screen.getByRole("tab", { name: "payments-prod", selected: true })).toBe(tab);
  expect(tab.parentElement!.dataset.unseen).toBe("false");
  // The next dialog has nothing to say about it.
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  expect(within(screen.getByRole("dialog")).queryByText(/is open in its tab/)).toBeNull();
});

// The search can have been for the vault that is in view, with the dialog.
test("the vault with the dialog is not said to wait in its tab", async () => {
  const { user, arrive } = await slow("build");
  const box = await secret(user);
  await arrive();
  await waitFor(() => expect(screen.getByRole("searchbox", { name: "Find a vault" })).toHaveProperty("value", "")); // it has opened what it found
  expect(screen.getByRole("tab", { name: "build-agents", selected: true }).parentElement!.dataset.unseen).toBe("false");
  expect(box().queryByText(/is open in its tab/)).toBeNull();
});

// An address is not forgotten while its vault waits.
test("a vault that opens late still leads to the item of its address", async () => {
  const { user, arrive } = await slow(address("secrets/db-password"));
  const box = await secret(user);
  await arrive();
  const tab = await screen.findByRole("tab", { name: "payments-prod, not looked at yet" });
  expect(screen.queryByRole("region", { name: "db-password" })).toBeNull(); // not under the dialog
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await user.click(tab);
  expect(await screen.findByRole("region", { name: "db-password" })).toBeTruthy();
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
});

// Closed without a look, it is not open any more, and no dialog says that it is.
test("a vault that opened late and was closed unseen is not said to be open any more", async () => {
  const { user, arrive } = await slow();
  const box = await secret(user);
  await arrive();
  await box().findByText("payments-prod is open in its tab.");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await user.click(screen.getByTitle("Close payments-prod"));
  expect(screen.getAllByRole("tab")).toHaveLength(1);
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  expect(within(screen.getByRole("dialog")).queryByText(/is open in its tab/)).toBeNull();
});

// What has come of a change is said in its vault, and Azure can take minutes for it. Whoever has gone on to another
// vault by then sees nothing of it, so the tab says that there is something, as for a vault that has opened late.
test.each([
  [
    "a deletion",
    "db-password was deleted. For a while it can be brought back.",
    async (user: ReturnType<typeof start>) => {
      let answer!: () => void;
      const real = go.DeleteSecret.getMockImplementation()!; // which takes it out of the vault: a later list that had it would say that it is back
      go.DeleteSecret.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))));
      await user.click(await screen.findByRole("button", { name: "Delete secret" }));
      return () => answer();
    },
  ],
  [
    "a purge",
    "old-login was purged. Its name is free again.",
    async (user: ReturnType<typeof start>) => {
      let answer!: (yes: boolean) => void;
      go.PurgeSecret.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
      await user.click(screen.getByRole("button", { name: "Deleted items" }));
      await user.click(await screen.findByRole("button", { name: "Purge old-login" }));
      await user.click(screen.getByRole("button", { name: "Close" }));
      expect(screen.getByText("Purging old-login…")).toBeTruthy(); // which the vault says in view
      return () => answer(true);
    },
  ],
  [
    "a key that Azure may have made",
    "The vault was read again, and it lists no key called tls-signing.",
    async (user: ReturnType<typeof start>) => {
      // Somebody gives up while Go asks, and only the list of keys tells then. It is slow.
      go.CreateKey.mockImplementationOnce(() => new Promise(() => {}));
      await user.click(screen.getByRole("button", { name: "Create something else" }));
      await user.click(screen.getByRole("menuitem", { name: "New key…" }));
      await user.type(within(screen.getByRole("dialog")).getByLabelText("Name"), "tls-signing");
      await user.click(screen.getByRole("button", { name: "Create" }));
      let arrive!: () => void;
      const real = go.Items.getMockImplementation()!;
      go.Items.mockImplementation(async (...args) => {
        if (args[0] === "payments-prod" && args[1] === Kind.Key) await new Promise<void>((resolve) => (arrive = resolve));
        return real(...args);
      });
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      expect(await screen.findByText(/^The key tls-signing may have been created\./)).toBeTruthy(); // in view as well
      return () => {
        go.Items.mockImplementation(real);
        arrive();
      };
    },
  ],
])("the tab of a vault that says what has come of %s while another vault is in view is marked until somebody looks", async (_, says, begin) => {
  const user = await open("payments-prod", "db-password");
  const end = await begin(user);
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  const tab = screen.getByRole("tab", { name: "payments-prod" });
  const panel = (vault: string) => within(screen.getByRole("tabpanel", { name: vault }));
  await panel("web-prod").findByRole("row", { name: /^cookie-key/ });
  expect(tab.parentElement!.dataset.unseen).toBe("false"); // going on to another vault is no news
  await act(async () => end());
  await waitFor(() => expect(tab.parentElement!.dataset.unseen).toBe("true"));
  expect(screen.getByRole("tab", { name: "payments-prod, not looked at yet" })).toBe(tab); // which a screen reader hears
  expect(tab.getAttribute("aria-selected")).toBe("false"); // nothing has moved
  expect(screen.getByRole("tab", { name: "web-prod" }).parentElement!.dataset.unseen).toBe("false");
  await user.click(tab);
  expect(screen.getByRole("tab", { name: "payments-prod", selected: true })).toBe(tab);
  expect(tab.parentElement!.dataset.unseen).toBe("false");
  expect(panel("payments-prod").getByText(says).closest("[role=status]")).toBeTruthy();
  // What it says is seen by now. A reading alone says nothing: secrets that are copied to the vault have it read again.
  await user.click(screen.getByRole("tab", { name: "web-prod" }));
  const copy = screen.getByRole("button", { name: "Copy secrets to another vault" });
  await waitFor(() => expect(copy.getAttribute("aria-disabled")).toBe("false"));
  const reads = () => go.Items.mock.calls.filter(([vault]) => vault === "payments-prod").length;
  const before = reads();
  await user.click(copy);
  await user.selectOptions(screen.getByRole("combobox", { name: "To" }), "payments-prod");
  await user.click(screen.getByRole("button", { name: "Copy" }));
  await user.click(await screen.findByRole("button", { name: "Done" }));
  await waitFor(() => expect(reads()).toBe(before + 3));
  await later(100);
  expect(tab.parentElement!.dataset.unseen).toBe("false");
  await user.click(tab);
  expect(await panel("payments-prod").findByRole("row", { name: /^cookie-key/ })).toBeTruthy();
  expect(panel("payments-prod").getByText(says)).toBeTruthy();
});

test("a vault in another tenant names it and offers the way in", async () => {
  go.Items.mockRejectedValue(trouble(Reason.WrongTenant, { tenant: fabrikam, signIn: "shared" }));
  const user = await open("web-prod");
  expect(await screen.findByText("This vault belongs to Fabrikam (fabrikam.com)")).toBeTruthy();
  go.SignIn.mockResolvedValue(next(ada));
  await user.click(screen.getByRole("button", { name: "Sign in there" }));
  expect(go.SignIn).toHaveBeenCalledExactlyOnceWith("shared");
});

test("a vault whose subscription is unknown still shows up", async () => {
  const unknown = "00000000-0000-0000-0000-000000000004";
  go.Vaults.mockResolvedValue([vault("shared", unknown), { ...vault("web-prod", "Production"), subscriptionId: "5" }]);
  start();
  await screen.findByRole("button", { name: "shared" });
  expect(screen.getAllByRole("group").map((g) => g.getAttribute("aria-label"))).toEqual(["Production", unknown]);
});
