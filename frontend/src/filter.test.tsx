import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import type { Vault } from "./api";
import { contoso, go, vault } from "./test/go";
import { later, start } from "./test/setup";

const settings = { theme: "system", clipboardSeconds: 30, pins: [] as string[], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" } };

const at = (name: string, subscription: string, resourceGroup: string, location: string): Vault => ({ ...vault(name, subscription), resourceGroup, location });
// Three subscriptions and three regions. Two of the subscriptions have a resource group that is called rg-people.
const company = [
  at("payments-prod", "Production", "rg-payments", "westeurope"),
  at("payroll-prod", "Production", "rg-people", "northeurope"),
  at("web-prod", "Production", "rg-web", "westeurope"),
  at("people-dev", "Development", "rg-people", "westeurope"),
  at("sandbox", "Development", "rg-sandbox", "northeurope"),
  at("partner-keys", "Partner", "rg-partner", "eastus"),
];
const everything = [
  ["Development", ["people-dev", "sandbox"]],
  ["Partner", ["partner-keys"]],
  ["Production", ["payments-prod", "payroll-prod", "web-prod"]],
];

/** begin starts the app with these vaults in its list. */
async function begin(vaults = company) {
  go.Vaults.mockResolvedValue(vaults);
  // As Go does: a vault is found by its name, its subscription and its resource group.
  go.FindVaults.mockImplementation(async (query) => vaults.filter((v) => [v.name, v.subscription, v.resourceGroup].some((text) => text.toLowerCase().includes(query.toLowerCase()))).map((v) => v.name));
  const user = start();
  await screen.findByRole("button", { name: vaults[0].name });
  return user;
}
type User = ReturnType<typeof start>;

const nav = () => within(screen.getByRole("navigation", { name: "Vaults" }));
const search = () => nav().getByRole("searchbox", { name: "Find a vault" });
const button = () => nav().getByRole("button", { name: /^Filter the vaults/ });
const panel = () => screen.queryByRole("dialog", { name: "Filter the vaults" });
/** line is the checkbox of a choice. Its name also says how many vaults it has, which is left out here. */
const line = (name: string) => within(panel()!).getByRole<HTMLInputElement>("checkbox", { name: new RegExp(`^${name} \\d+ vaults?$`) });
/** lines are the choices of a group as a screen reader says them, and "x" before those that are chosen. */
const lines = (group: string) =>
  within(within(panel()!).getByRole("group", { name: group }))
    .getAllByRole<HTMLInputElement>("checkbox")
    .map((box) => `${box.checked ? "x " : ""}${box.closest("label")!.textContent}`);
/** listed is what the list shows: every heading with its vaults. */
const listed = () =>
  nav()
    .queryAllByRole("group")
    .filter((group) => group.matches("section"))
    .map((group) => [group.getAttribute("aria-label"), within(group).queryAllByRole("button", { name: /^[a-z-]+$/ }).map((b) => b.textContent)]);

/** choose opens the filter, ticks what is named, and closes it. */
async function choose(user: User, ...names: string[]) {
  await user.click(button());
  for (const name of names) await user.click(line(name));
  await user.keyboard("{Escape}");
}

test.each([
  ["Subscription", "Development", [["Development", ["people-dev", "sandbox"]]]],
  ["Resource group", "rg-web", [["Production", ["web-prod"]]]],
  // A subscription without a vault there has no heading either.
  ["Region", "northeurope", [["Development", ["sandbox"]], ["Production", ["payroll-prod"]]]],
])("the list shows the vaults of a chosen %s, and all of them without it", async (group, name, left) => {
  const user = await begin();
  expect(listed()).toEqual(everything);
  await user.click(button());
  const box = within(within(panel()!).getByRole("group", { name: group })).getByRole<HTMLInputElement>("checkbox", { name: new RegExp(`^${name} `) });
  expect(box.checked).toBe(false);
  await user.click(box);
  expect(box.checked).toBe(true);
  expect(listed()).toEqual(left);
  await user.click(box);
  expect(listed()).toEqual(everything);
});

test("the filter offers what the vaults have, each with the number of its vaults", async () => {
  const user = await begin();
  await user.click(button());
  expect(within(panel()!).getAllByRole("group").map((group) => group.querySelector("legend")!.textContent)).toEqual(["Subscription", "Resource group", "Region"]);
  expect(lines("Subscription")).toEqual(["Development 2 vaults", "Partner 1 vault", "Production 3 vaults"]);
  expect(lines("Region")).toEqual(["eastus 1 vault", "northeurope 2 vaults", "westeurope 3 vaults"]);
});

// Azure keeps the names of some subscriptions to itself. Those are called by their IDs, which start with a
// digit as often as not, and would come before all the others.
test("a subscription without a name comes after those that have one, as in the list", async () => {
  const unnamed = "0b1f6471-1bf0-4dda-aec3-cb9272f09590";
  const user = await begin([
    { ...at("a-one", "Production", "rg-a", "westeurope"), subscriptionId: "9f3c2a10-5d4e-4b6a-8c7d-1e2f3a4b5c6d" },
    { ...at("b-two", unnamed, "rg-b", "westeurope"), subscriptionId: unnamed },
    { ...at("c-three", "Zone", "rg-c", "westeurope"), subscriptionId: "5a6b7c8d-0000-4000-8000-123456789abc" },
  ]);
  await user.click(button());
  expect(lines("Subscription")).toEqual(["Production 1 vault", "Zone 1 vault", `${unnamed} 1 vault`]);
  expect(listed().map(([name]) => name)).toEqual(["Production", "Zone", unnamed]);
});

// One subscription, one resource group and one region are still a list each: it tells what there is.
test("a group with one choice is shown", async () => {
  const user = await begin([company[0]]);
  await user.click(button());
  expect(["Subscription", "Resource group", "Region"].map(lines)).toEqual([["Production 1 vault"], ["rg-payments 1 vault"], ["westeurope 1 vault"]]);
});

test("the filter takes any of what is chosen in a group, and something of every group", async () => {
  const user = await begin();
  await user.click(button());
  await user.click(line("northeurope"));
  await user.click(line("eastus"));
  expect(listed()).toEqual([["Development", ["sandbox"]], ["Partner", ["partner-keys"]], ["Production", ["payroll-prod"]]]);
  await user.click(line("Production"));
  expect(listed()).toEqual([["Production", ["payroll-prod"]]]);
  await user.click(line("Development"));
  expect(listed()).toEqual([["Development", ["sandbox"]], ["Production", ["payroll-prod"]]]);
  await user.click(line("rg-sandbox"));
  expect(listed()).toEqual([["Development", ["sandbox"]]]);
});

test("a vault shows if it fits the filter and what is typed", async () => {
  const user = await begin();
  await choose(user, "westeurope");
  await user.type(search(), "pay");
  await waitFor(() => expect(listed()).toEqual([["Production", ["payments-prod"]]]));
  // Enter opens what the list shows first, and never a vault that the filter has taken out of it.
  await user.clear(search());
  await user.type(search(), "payroll-prod{Enter}");
  await later(500);
  expect(listed()).toEqual([]);
  expect(screen.queryByRole("tab")).toBeNull();
  expect(go.AllowVault).not.toHaveBeenCalled();
  await user.clear(search());
  await user.type(search(), "pay{Enter}");
  expect(await screen.findByRole("tab", { name: "payments-prod", selected: true })).toBeTruthy();
  // The search is over then. The filter stays.
  await waitFor(() => expect(listed()).toEqual([["Development", ["people-dev"]], ["Production", ["payments-prod", "web-prod"]]]));
});

// Enter opens the vault of that name, or else what the list shows first. If the filter hides the vault of that
// name, the first one in the list is another vault, which nobody has asked for.
test("the whole name of a vault that the filter hides opens no other vault, and the list says that the filter hides it", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  const user = await begin([at("payments", "Production", "rg-a", "westeurope"), at("payments-old", "Development", "rg-b", "westeurope"), at("build-agents-old", "Development", "rg-b", "westeurope")]);
  await choose(user, "Development");
  await user.type(search(), "Payments{Enter}");
  await later(500);
  expect(listed()).toEqual([["Development", ["payments-old"]]]);
  expect(nav().getByRole("status").textContent).toBe("The filter hides Payments.");
  expect(nav().queryByText(/^(↩|Enter)$/)).toBeNull(); // nothing is marked as what the key opens
  // Nor does the name of a pinned vault that Azure does not list, and that fits no filter.
  await user.clear(search());
  await user.type(search(), "build-agents{Enter}");
  await later(500);
  expect(listed()).toEqual([["Development", ["build-agents-old"]]]);
  expect(nav().getByRole("status").textContent).toBe("The filter hides build-agents.");
  expect(screen.queryByRole("tab")).toBeNull();
  expect(go.AllowVault).not.toHaveBeenCalled();
  // Without the filter both are there, and Enter opens the vault of that name.
  await user.click(nav().getByRole("button", { name: "Clear the filter" }));
  await user.type(search(), "{Enter}");
  expect(await screen.findByRole("tab", { name: "build-agents", selected: true })).toBeTruthy();
  await user.type(search(), "payments{Enter}");
  expect(await screen.findByRole("tab", { name: "payments", selected: true })).toBeTruthy();
});

test("resource groups are those of the chosen subscriptions", async () => {
  const user = await begin();
  await user.click(button());
  expect(lines("Resource group")).toEqual(["rg-partner 1 vault", "rg-payments 1 vault", "rg-people Development 1 vault", "rg-people Production 1 vault", "rg-sandbox 1 vault", "rg-web 1 vault"]);
  await user.click(line("Production"));
  expect(lines("Resource group")).toEqual(["rg-payments 1 vault", "rg-people 1 vault", "rg-web 1 vault"]);
  await user.click(line("rg-web"));
  expect(listed()).toEqual([["Production", ["web-prod"]]]);
  // Another subscription brings its own along, and what is chosen stays chosen.
  await user.click(line("Partner"));
  expect(lines("Resource group")).toEqual(["rg-partner 1 vault", "rg-payments 1 vault", "rg-people 1 vault", "x rg-web 1 vault"]);
});

test("a resource group goes out of the filter with its subscription", async () => {
  const user = await begin();
  await user.click(button());
  await user.click(line("Production"));
  await user.click(line("rg-web"));
  await user.click(line("Partner"));
  await user.click(line("Production"));
  expect(lines("Resource group")).toEqual(["rg-partner 1 vault"]);
  expect(listed()).toEqual([["Partner", ["partner-keys"]]]);
  // Also with the last subscription, after which all resource groups are on offer again.
  await user.click(line("rg-partner"));
  await user.click(line("Partner"));
  expect(lines("Resource group")).toEqual(["rg-partner 1 vault", "rg-payments 1 vault", "rg-people Development 1 vault", "rg-people Production 1 vault", "rg-sandbox 1 vault", "rg-web 1 vault"]);
  expect(listed()).toEqual(everything);
  expect(button().getAttribute("aria-label")).toBe("Filter the vaults");
});

test("a subscription that is taken off leaves the resource groups of the others chosen", async () => {
  const user = await begin();
  await user.click(button());
  for (const name of ["Production", "Partner", "rg-web", "rg-partner"]) await user.click(line(name));
  expect(listed()).toEqual([["Partner", ["partner-keys"]], ["Production", ["web-prod"]]]);
  await user.click(line("Production"));
  expect(lines("Resource group")).toEqual(["x rg-partner 1 vault"]);
  expect(listed()).toEqual([["Partner", ["partner-keys"]]]);
  // Under the field it is the same.
  await user.click(line("Production"));
  await user.click(line("rg-web"));
  await user.click(within(chosen()!).getByRole("button", { name: "Remove the filter Production" }));
  expect(labels()).toEqual(["Remove the filter Partner", "Remove the filter rg-partner", "Clear"]);
});

// It cannot be taken off in the panel any more, and with the subscription it would leave no vault.
test("a resource group that is not on offer any more does not count", async () => {
  const user = await begin();
  await user.click(button());
  await user.click(line("rg-sandbox"));
  expect(listed()).toEqual([["Development", ["sandbox"]]]);
  await user.click(line("Production"));
  expect(lines("Resource group")).toEqual(["rg-payments 1 vault", "rg-people 1 vault", "rg-web 1 vault"]);
  expect(listed()).toEqual([["Production", ["payments-prod", "payroll-prod", "web-prod"]]]);
  expect(button().getAttribute("aria-label")).toBe("Filter the vaults, 1 chosen");
});

test("a resource group whose name two subscriptions have is a choice in each, and says which one it is in", async () => {
  const user = await begin();
  await user.click(button());
  await user.click(line("rg-people Development"));
  expect(line("rg-people Production").checked).toBe(false);
  expect(listed()).toEqual([["Development", ["people-dev"]]]);
  await user.click(line("rg-people Production"));
  expect(listed()).toEqual([["Development", ["people-dev"]], ["Production", ["payroll-prod"]]]);
  // With one of the subscriptions chosen there is one such group, and nothing to tell apart.
  await user.click(line("Production"));
  expect(lines("Resource group")).toEqual(["rg-payments 1 vault", "x rg-people 1 vault", "rg-web 1 vault"]);
  expect(listed()).toEqual([["Production", ["payroll-prod"]]]);
});

// To Azure, RG-People and rg-people are one resource group. It gives the name back as each vault was made with it.
test("a resource group that is written with other capitals is the same choice", async () => {
  const user = await begin([
    at("a-one", "Production", "RG-People", "westeurope"),
    at("b-two", "Production", "rg-people", "westeurope"),
    at("c-three", "Production", "rg-web", "westeurope"),
    at("d-four", "Development", "Rg-People", "westeurope"),
  ]);
  await user.click(button());
  // As the first vault has it. The one of the same name in another subscription is still another one.
  expect(lines("Resource group")).toEqual(["Rg-People Development 1 vault", "RG-People Production 2 vaults", "rg-web 1 vault"]);
  await user.click(line("RG-People Production"));
  expect(listed()).toEqual([["Production", ["a-one", "b-two"]]]);
  expect(labels()).toEqual(["Remove the filter RG-People in Production"]);
  await user.click(line("Production"));
  expect(lines("Resource group")).toEqual(["x RG-People 2 vaults", "rg-web 1 vault"]);
});

// Nobody could tell what a line without a word is for.
test("a vault without a resource group or a region adds no line to the filter", async () => {
  const user = await begin([at("a-one", "Production", "", ""), at("b-two", "Production", "rg-web", "westeurope")]);
  await user.click(button());
  expect(["Subscription", "Resource group", "Region"].map(lines)).toEqual([["Production 2 vaults"], ["rg-web 1 vault"], ["westeurope 1 vault"]]);
  await user.click(line("westeurope"));
  expect(listed()).toEqual([["Production", ["b-two"]]]);
});

// Azure lets two subscriptions have one name. Only their IDs tell them apart then, and the start of one is enough.
test("subscriptions of the same name say the start of their IDs, also behind their resource groups", async () => {
  const [first, second] = ["0b1f6471-1bf0-4dda-aec3-cb9272f09590", "9f3c2a10-5d4e-4b6a-8c7d-1e2f3a4b5c6d"];
  const user = await begin([
    { ...at("a-one", "Visual Studio Enterprise", "rg-shared", "westeurope"), subscriptionId: first },
    { ...at("b-two", "Visual Studio Enterprise", "rg-shared", "westeurope"), subscriptionId: second },
    { ...at("c-three", "Visual Studio Enterprise", "rg-own", "westeurope"), subscriptionId: second },
    { ...at("d-four", "Production", "rg-shared", "westeurope"), subscriptionId: "01234567-0000-4000-8000-123456789abc" },
  ]);
  await user.click(button());
  expect(lines("Subscription")).toEqual(["Production 1 vault", "Visual Studio Enterprise 0b1f6471 1 vault", "Visual Studio Enterprise 9f3c2a10 2 vaults"]);
  expect(lines("Resource group")).toEqual([
    "rg-own 1 vault",
    "rg-shared Production 1 vault",
    "rg-shared Visual Studio Enterprise 0b1f6471 1 vault",
    "rg-shared Visual Studio Enterprise 9f3c2a10 1 vault",
  ]);
  await user.click(line("Visual Studio Enterprise 9f3c2a10"));
  expect(listed()).toEqual([["Visual Studio Enterprise", ["b-two", "c-three"]]]);
  expect(chosen()!.textContent).toBe("Visual Studio Enterprise 9f3c2a10");
  expect(labels()).toEqual(["Remove the filter Visual Studio Enterprise 9f3c2a10"]);
  await user.click(line("Visual Studio Enterprise 9f3c2a10"));
  await user.click(line("rg-shared Visual Studio Enterprise 0b1f6471"));
  await user.click(line("rg-shared Production"));
  expect(listed()).toEqual([["Production", ["d-four"]], ["Visual Studio Enterprise", ["a-one"]]]);
  expect(within(chosen()!).getAllByText(/./).map((e) => e.textContent)).toEqual(["rg-shared", "Production", "rg-shared", "Visual Studio Enterprise 0b1f6471", "Clear"]);
  expect(labels()).toEqual(["Remove the filter rg-shared in Production", "Remove the filter rg-shared in Visual Studio Enterprise 0b1f6471", "Clear"]);
});

test("the pinned vaults follow the filter", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["web-prod", "sandbox", "build-agents"] });
  const user = await begin();
  await screen.findByRole("button", { name: "build-agents" });
  expect(listed()).toEqual([["Pinned", ["build-agents", "sandbox", "web-prod"]], ...everything]);
  // Azure has not said where build-agents is, so it fits no filter.
  await choose(user, "westeurope");
  expect(listed()).toEqual([["Pinned", ["web-prod"]], ["Development", ["people-dev"]], ["Production", ["payments-prod", "web-prod"]]]);
  await choose(user, "westeurope", "eastus");
  expect(listed()).toEqual([["Partner", ["partner-keys"]]]);
});

// Azure takes a name of a vault in any capitals, and a pin keeps it as it was typed.
test("a pinned vault that is written with other capitals follows the filter as well", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["Web-PROD", "SandBox"] });
  const user = await begin();
  const pinned = () => within(nav().getByRole("group", { name: "Pinned" })).getAllByRole("button", { name: /^[a-z-]+$/i }).map((b) => b.textContent);
  expect(pinned()).toEqual(["SandBox", "Web-PROD"]);
  await choose(user, "westeurope");
  expect(pinned()).toEqual(["Web-PROD"]);
});

test("a subscription has no heading when the filter leaves none of its vaults, and a folded one counts what is left", async () => {
  go.Settings.mockResolvedValue({ ...settings, folded: { [contoso]: ["partner", "development"] } });
  const user = await begin();
  expect(nav().getByRole("button", { name: "Partner 1 vault", expanded: false })).toBeTruthy();
  expect(nav().getByRole("button", { name: "Development 2 vaults", expanded: false })).toBeTruthy();
  await choose(user, "westeurope");
  expect(listed()).toEqual([["Development", []], ["Production", ["payments-prod", "web-prod"]]]);
  expect(nav().getByRole("button", { name: "Development 1 vault", expanded: false })).toBeTruthy();
  expect(nav().queryByText("Partner")).toBeNull();
});

// The list of vaults is drawn anew for every move of its edge, and for much else. What the filter has to choose
// from is the same then, and working it out takes a while where there are thousands of vaults.
test("what the filter has to choose from is worked out when the vaults or the choices change, and not at every draw", async () => {
  // Without a region in the filter, nothing else asks where a vault is.
  let asked = 0;
  const counted = company.map((v) => Object.defineProperty({ ...v }, "location", { get: () => (asked++, v.location) }));
  const user = await begin(counted);
  const once = asked; // for the vaults that have come
  expect(once).toBeGreaterThan(0);
  const edge = screen.getByRole("separator", { name: "Width of the list of vaults" });
  fireEvent.pointerDown(edge, { clientX: 256, pointerId: 7, button: 0 });
  for (let x = 260; x <= 300; x += 4) fireEvent.pointerMove(edge, { clientX: x, pointerId: 7 });
  expect(edge.getAttribute("aria-valuenow")).toBe("300");
  await user.type(search(), "pay");
  await waitFor(() => expect(listed()).toEqual([["Production", ["payments-prod", "payroll-prod"]]]));
  await user.click(button());
  expect(asked).toBe(once);
  await user.click(line("Development"));
  expect(asked).toBe(2 * once);
  expect(lines("Resource group")).toEqual(["rg-people 1 vault", "rg-sandbox 1 vault"]);
});

test("the button of the filter says what it opens, and how much is chosen", async () => {
  const user = await begin();
  expect(button().getAttribute("aria-label")).toBe("Filter the vaults");
  expect(button().title).toBe("Filter the vaults");
  expect(button().getAttribute("aria-haspopup")).toBe("dialog");
  expect(button().getAttribute("aria-expanded")).toBe("false");
  expect(button().dataset.on).toBe("false");
  // It is at the end of the row of the field.
  expect(search().compareDocumentPosition(button()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  await user.click(button());
  expect(button().getAttribute("aria-expanded")).toBe("true");
  await user.click(line("Development"));
  await user.click(line("eastus"));
  expect(button().getAttribute("aria-label")).toBe("Filter the vaults, 2 chosen");
  expect(button().dataset.on).toBe("true");
  // A click on it closes the panel again.
  await user.click(button());
  expect(panel()).toBeNull();
  expect(button().getAttribute("aria-expanded")).toBe("false");
  expect(button().getAttribute("aria-label")).toBe("Filter the vaults, 2 chosen");
});

test("without vaults there is nothing to filter", async () => {
  go.Vaults.mockResolvedValue([]);
  start();
  await screen.findByText(/No vaults are listed/);
  expect(nav().queryByRole("button", { name: /^Filter/ })).toBeNull();
});

test.each(["{Enter}", " "])("the filter takes only the keyboard, and the key %j opens it", async (key) => {
  const user = await begin();
  act(() => button().focus());
  await user.keyboard(key);
  const boxes = within(panel()!).getAllByRole<HTMLInputElement>("checkbox");
  expect(boxes).toHaveLength(12);
  expect(document.activeElement).toBe(boxes[0]);
  await user.keyboard(" ");
  expect(boxes[0].checked).toBe(true);
  expect(listed()).toEqual([["Development", ["people-dev", "sandbox"]]]);
  // Tab goes through what is on offer now, and around: not on to what is behind the panel.
  const now = within(panel()!).getAllByRole("checkbox");
  expect(now).toHaveLength(8);
  for (const box of now.slice(1)) {
    await user.tab();
    expect(document.activeElement).toBe(box);
  }
  await user.tab();
  expect(document.activeElement).toBe(now[0]);
  await user.tab({ shift: true });
  expect(document.activeElement).toBe(now.at(-1));
  await user.keyboard("{Escape}");
  expect(panel()).toBeNull();
  expect(document.activeElement).toBe(button());
  expect(listed()).toEqual([["Development", ["people-dev", "sandbox"]]]);
});

// Escape also closes the details of an item and clears a search. In the panel it is for the panel.
test("Escape in the filter closes nothing else", async () => {
  const user = await begin();
  await user.click(nav().getByRole("button", { name: "payments-prod" }));
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  expect(await screen.findByRole("region", { name: "db-password" })).toBeTruthy();
  await user.click(button());
  await user.keyboard("{Escape}");
  expect(panel()).toBeNull();
  expect(screen.getByRole("region", { name: "db-password" })).toBeTruthy();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("region", { name: "db-password" })).toBeNull();
});

// A press on a word or a gap of the panel gives the keyboard to no checkbox. Without it, the panel would not
// hear a key, and Escape would close the details of the item behind it.
test("the filter keeps the keyboard after a click beside its checkboxes, and Escape still closes only it", async () => {
  const user = await begin();
  await user.click(nav().getByRole("button", { name: "payments-prod" }));
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await user.click(button());
  const boxes = within(panel()!).getAllByRole("checkbox");
  await user.click(within(panel()!).getByText("Region"));
  expect(document.activeElement).toBe(panel());
  // Tab goes on to the checkboxes from there, and not to what is behind the panel.
  await user.tab();
  expect(document.activeElement).toBe(boxes[0]);
  await user.click(within(panel()!).getByText("Region"));
  await user.tab({ shift: true });
  expect(document.activeElement).toBe(boxes.at(-1));
  await user.click(within(panel()!).getByText("Region"));
  await user.keyboard("{Escape}");
  expect(panel()).toBeNull();
  expect(screen.getByRole("region", { name: "db-password" })).toBeTruthy();
  expect(document.activeElement).toBe(button());
});

// On a Mac, a press gives the keyboard to no checkbox either: the web view there takes it from whatever had it.
test("the filter takes the keyboard when a click inside it has left that on nothing, and Escape is for it also without", async () => {
  const user = await begin();
  await user.click(nav().getByRole("button", { name: "payments-prod" }));
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await user.click(button());
  act(() => (document.activeElement as HTMLElement).blur());
  fireEvent.click(line("Development"));
  expect(line("Development").checked).toBe(true);
  expect(document.activeElement).toBe(panel());
  // Whatever else leaves the keyboard on nothing, Escape still closes the panel, and not the details behind it.
  act(() => panel()!.blur());
  expect(document.activeElement).toBe(document.body);
  await user.keyboard("{Escape}");
  expect(panel()).toBeNull();
  expect(screen.getByRole("region", { name: "db-password" })).toBeTruthy();
  expect(document.activeElement).toBe(button());
  expect(listed()).toEqual([["Development", ["people-dev", "sandbox"]]]);
});

test("a click outside the filter closes it and gives the keyboard back to its button", async () => {
  const user = await begin();
  await user.click(button());
  await user.click(line("Development"));
  // A click in the panel is not one outside of it, also not beside a checkbox.
  await user.click(within(panel()!).getByText("Region"));
  expect(panel()).toBeTruthy();
  await user.click(screen.getByRole("heading", { name: "Open a vault" }));
  expect(panel()).toBeNull();
  expect(document.activeElement).toBe(button());
  expect(listed()).toEqual([["Development", ["people-dev", "sandbox"]]]);
});

// A right click opens a menu where there is one, and takes the keyboard from nothing where there is none.
test("a right click outside the filter closes it, and one inside does not", async () => {
  const user = await begin();
  await user.click(button());
  fireEvent.contextMenu(within(panel()!).getByText("Region"));
  expect(panel()).toBeTruthy();
  fireEvent.contextMenu(screen.getByRole("heading", { name: "Open a vault" }));
  expect(panel()).toBeNull();
  expect(document.activeElement).toBe(button());
});

test("the filter closes when the keyboard goes elsewhere, and leaves it there", async () => {
  const user = await begin();
  await user.click(button());
  await user.click(search());
  expect(panel()).toBeNull();
  expect(document.activeElement).toBe(search());
  // The shortcut for the field is one way there.
  await user.click(button());
  expect(document.activeElement).toBe(within(panel()!).getAllByRole("checkbox")[0]);
  await user.keyboard("{Control>}k{/Control}sand");
  expect(panel()).toBeNull();
  expect(document.activeElement).toBe(search());
  await waitFor(() => expect(listed()).toEqual([["Development", ["sandbox"]]]));
});

const chosen = () => nav().queryByRole("group", { name: "Filter" });
/** labels are the buttons under the field, as a screen reader says them. */
const labels = () => within(chosen()!).getAllByRole("button").map((b) => b.getAttribute("aria-label") ?? b.textContent);

test("what the filter is set to shows under the field, and each can be taken off there", async () => {
  const user = await begin();
  expect(chosen()).toBeNull();
  await choose(user, "Production", "rg-web", "westeurope");
  expect(within(chosen()!).getAllByText(/./).map((e) => e.textContent)).toEqual(["Production", "rg-web", "westeurope", "Clear"]);
  expect(labels()).toEqual(["Remove the filter Production", "Remove the filter rg-web", "Remove the filter westeurope", "Clear"]);
  expect(listed()).toEqual([["Production", ["web-prod"]]]);
  await user.click(within(chosen()!).getByRole("button", { name: "Remove the filter rg-web" }));
  expect(listed()).toEqual([["Production", ["payments-prod", "web-prod"]]]);
  // One alone needs no other button to take it off.
  await user.click(within(chosen()!).getByRole("button", { name: "Remove the filter westeurope" }));
  expect(labels()).toEqual(["Remove the filter Production"]);
  await user.click(within(chosen()!).getByRole("button", { name: "Remove the filter Production" }));
  expect(chosen()).toBeNull();
  expect(listed()).toEqual(everything);
  // The panel has it the same way.
  await user.click(button());
  expect(within(panel()!).queryAllByRole("checkbox", { checked: true })).toEqual([]);
});

test("Clear takes off all that the filter is set to", async () => {
  const user = await begin();
  await choose(user, "Development", "eastus");
  expect(listed()).toEqual([]);
  await user.click(within(chosen()!).getByRole("button", { name: "Clear" }));
  expect(chosen()).toBeNull();
  expect(listed()).toEqual(everything);
});

// All resource groups are on offer again then, and this one would still be chosen.
test("a subscription that is taken off under the field takes its resource groups along", async () => {
  const user = await begin();
  await choose(user, "Development", "rg-sandbox");
  expect(listed()).toEqual([["Development", ["sandbox"]]]);
  await user.click(within(chosen()!).getByRole("button", { name: "Remove the filter Development" }));
  expect(chosen()).toBeNull();
  expect(listed()).toEqual(everything);
});

// A long name is cut in the narrow panel and in its label. The pointer still gets all of it.
test("the lines of the filter and its labels say in a tooltip what is cut, and a subscription its ID", async () => {
  const id = "0b1f6471-1bf0-4dda-aec3-cb9272f09590";
  const user = await begin(company.map((v) => (v.subscription === "Development" ? { ...v, subscriptionId: id } : v)));
  await user.click(button());
  const tip = (name: string) => line(name).closest("label")!.title;
  expect(tip("Development")).toBe(`Development, subscription ${id}`);
  expect(tip("rg-web")).toBe("rg-web");
  expect(tip("rg-people Development")).toBe("rg-people in Development");
  expect(tip("eastus")).toBe("eastus");
  for (const name of ["rg-people Development", "eastus"]) await user.click(line(name));
  const tips = () => [...chosen()!.querySelectorAll<HTMLElement>("span[title]")].map((label) => label.title);
  expect(tips()).toEqual(["rg-people in Development", "eastus"]);
  expect(within(chosen()!).getAllByRole("button").map((b) => b.title)).toEqual(["Remove the filter rg-people in Development", "Remove the filter eastus", ""]);
});

// The two would read the same there.
test("a resource group whose name two subscriptions have says under the field which one it is in", async () => {
  const user = await begin();
  await user.click(button());
  await user.click(line("rg-people Development"));
  expect(chosen()!.textContent).toBe("rg-people Development");
  expect(labels()).toEqual(["Remove the filter rg-people in Development"]);
  await user.click(line("rg-people Production"));
  expect(labels()).toEqual(["Remove the filter rg-people in Development", "Remove the filter rg-people in Production", "Clear"]);
  // With one of the subscriptions chosen there is one such group, and nothing to tell apart.
  await user.click(line("Production"));
  expect(labels()).toEqual(["Remove the filter Production", "Remove the filter rg-people", "Clear"]);
});

const status = () => nav().getByRole("status");

test("a filter that no vault fits says so, and is cleared from there", async () => {
  const user = await begin();
  await choose(user, "Partner", "westeurope");
  expect(listed()).toEqual([]);
  expect(status().textContent).toBe("No vault fits the filter.");
  // There are vaults, and nothing was typed that could match.
  expect(nav().queryByText(/No vaults are listed/)).toBeNull();
  expect(nav().queryByText("No vault matches.")).toBeNull();
  await user.click(nav().getByRole("button", { name: "Clear the filter" }));
  expect(listed()).toEqual(everything);
  expect(status().textContent).toBe("");
  expect(nav().queryByRole("button", { name: "Clear the filter" })).toBeNull();
  expect(chosen()).toBeNull();
});

test("a search that finds vaults, but none that fits the filter, says which of the two it is", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  const user = await begin();
  await screen.findByRole("button", { name: "build-agents" });
  await choose(user, "Development");
  await user.type(search(), "web-p");
  await waitFor(() => expect(status().textContent).toBe("Nothing that matches web-p fits the filter."));
  expect(listed()).toEqual([]);
  expect(nav().queryByText("No vault matches.")).toBeNull();
  expect(nav().getByRole("button", { name: "Clear the filter" })).toBeTruthy();
  // A pinned vault that Azure does not list is found by its name, and fits no filter.
  await user.clear(search());
  await user.type(search(), "build");
  await waitFor(() => expect(status().textContent).toBe("Nothing that matches build fits the filter."));
  // Nor is a vault that is found by its resource group or its subscription named like what was typed.
  await user.clear(search());
  await user.type(search(), "rg-web");
  await waitFor(() => expect(status().textContent).toBe("Nothing that matches rg-web fits the filter."));
  await user.clear(search());
  await user.type(search(), "partner");
  await waitFor(() => expect(status().textContent).toBe("Nothing that matches partner fits the filter."));
  // What no vault is named like is not the filter's doing, and clearing it would not help.
  await user.clear(search());
  await user.type(search(), "no such vault");
  expect(await nav().findByText("No vault matches.")).toBeTruthy();
  expect(status().textContent).toBe("");
  expect(nav().queryByRole("button", { name: "Clear the filter" })).toBeNull();
  // Without the filter, the search shows what it has found.
  await user.clear(search());
  await user.type(search(), "web");
  await user.click(await nav().findByRole("button", { name: "Clear the filter" }));
  expect(listed()).toEqual([["Production", ["web-prod"]]]);
});

// An address names its vault. The list shows no vault then, which is not the filter's doing, and the pinned
// vaults that it leaves out are not what the filter has hidden.
test("the address of a secret leads to it whatever the filter is set to, and nothing says that no vault fits", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents", "sandbox"] });
  const user = await begin();
  await screen.findByRole("button", { name: "build-agents" });
  await choose(user, "eastus");
  await user.click(search());
  await user.paste("https://payments-prod.vault.azure.net/secrets/db-password");
  expect(nav().getByRole("button", { name: "Open db-password in payments-prod" })).toBeTruthy();
  expect(listed()).toEqual([]);
  expect(status().textContent).toBe("");
  expect(nav().queryByRole("button", { name: "Clear the filter" })).toBeNull();
  await user.keyboard("{Enter}");
  expect(await screen.findByRole("region", { name: "db-password" })).toBeTruthy();
  expect(screen.getByRole("tab", { name: "payments-prod", selected: true })).toBeTruthy();
  // The filter is as it was.
  expect(listed()).toEqual([["Partner", ["partner-keys"]]]);
});

test("a screen reader hears how many vaults fit the filter, each time it changes", async () => {
  const user = await begin();
  expect(status().textContent).toBe("");
  await user.click(button());
  await user.click(line("Partner"));
  expect(status().textContent).toBe("1 vault fits the filter.");
  await user.click(line("Development"));
  expect(status().textContent).toBe("3 vaults fit the filter.");
  await user.click(line("Partner"));
  await user.click(line("northeurope"));
  expect(status().textContent).toBe("1 vault fits the filter.");
  // Another filter with as many vaults is said as well. That takes a new line: one that stays as it is is not read again.
  const said = status().firstChild;
  await user.click(line("rg-sandbox"));
  expect(status().textContent).toBe("1 vault fits the filter.");
  expect(status().firstChild).not.toBe(said);
  // With a search, fewer are left than fit the filter. It says how many the list shows then.
  await user.click(line("rg-sandbox"));
  await user.click(line("northeurope"));
  await user.keyboard("{Escape}");
  expect(status().textContent).toBe("2 vaults fit the filter.");
  await user.type(search(), "sand");
  await waitFor(() => expect(status().textContent).toBe("1 vault is listed."));
  await user.clear(search());
  await user.type(search(), "dev");
  await waitFor(() => expect(status().textContent).toBe("2 vaults are listed."));
  await user.clear(search());
  await waitFor(() => expect(status().textContent).toBe("2 vaults fit the filter."));
});

// The choices are those of the tenant that the user has left.
test("the filter is cleared when the tenant changes", async () => {
  const user = await begin();
  await choose(user, "Development");
  expect(listed()).toEqual([["Development", ["people-dev", "sandbox"]]]);
  await user.click(await screen.findByRole("button", { name: "Contoso (contoso.com)" }));
  await user.click(within(await screen.findByRole("dialog", { name: "Change the tenant" })).getByRole("button", { name: "Fabrikam (fabrikam.com)" }));
  await screen.findByRole("button", { name: "Fabrikam (fabrikam.com)" });
  await waitFor(() => expect(listed()).toEqual(everything));
  expect(chosen()).toBeNull();
  expect(button().getAttribute("aria-label")).toBe("Filter the vaults");
});

test("a name from Azure is text in the filter and never markup, and keeps its own direction", async () => {
  const evil = `<img src=x onerror="document.title='owned'"><b>bold</b>`;
  const user = await begin([
    { ...at("payments-prod", evil, evil, evil), subscriptionId: "1" },
    { ...at("web-prod", evil, evil, evil), subscriptionId: "2" },
  ]);
  await user.click(button());
  // Two subscriptions, their resource groups with the subscription behind each, and a region.
  expect(within(panel()!).getAllByText(evil, { exact: false }).map((e) => e.tagName)).toEqual(Array(7).fill("BDI"));
  for (const box of within(panel()!).getAllByRole("checkbox").slice(2)) await user.click(box);
  expect(within(chosen()!).getAllByText(evil, { exact: false }).map((e) => e.tagName)).toEqual(Array(5).fill("BDI"));
  expect(labels()).toEqual([`Remove the filter ${evil} in ${evil} 1`, `Remove the filter ${evil} in ${evil} 2`, `Remove the filter ${evil}`, "Clear"]);
  expect(document.querySelector("img, b")).toBeNull();
  expect(document.title).not.toBe("owned");
});
