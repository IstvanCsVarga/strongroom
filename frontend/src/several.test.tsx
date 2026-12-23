import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { expect, onTestFinished, test } from "vitest";
import { Kind, Reason } from "./api";
import type { Report } from "./ChangeDialog";
import { cancelled, contents, days, go, item, trouble } from "./test/go";
import { later as after, open } from "./test/setup";

const grid = () => screen.getByRole("grid", { name: "Contents of payments-prod" });
const row = (name: string) => screen.findByRole("row", { name: new RegExp(`^${name}\\b`) });
const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const selected = () => screen.queryAllByRole("row", { selected: true }).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim().replace(" Disabled", ""));
const bar = () => screen.queryByRole("group", { name: "Selected items" });
const button = (name: string) => within(bar()!).getByRole("button", { name });
const off = (name: string) => [button(name).getAttribute("aria-disabled"), button(name).title];
const box = () => within(screen.getByRole("dialog"));
const news = () => screen.getAllByRole("status").map((s) => s.textContent).join(" ");
const nobody = "This is for secrets that do not belong to a certificate. None is selected.";
/** rightClick presses the other button of the mouse. */
const rightClick = (user: UserEvent, target: Element) => user.pointer({ keys: "[MouseRight]", target });
const menu = () => screen.queryByRole("menu");
const entries = () => within(screen.getByRole("menu")).getAllByRole("menuitem").map((e) => e.textContent);
const entry = (name: string) => within(screen.getByRole("menu")).getByRole("menuitem", { name });
const offered = ["Copy 2 secrets to a vault…", "Save 2 secrets to a file…", "Switch on 2 secrets", "Switch off 2 secrets", "Delete 2 secrets…", "Clear selection"];
const all = ["Copy to a vault…", "Save to a file…", "Switch on", "Switch off", "Delete…"];
/** said is what the dialog says where screen readers listen, line by line. */
const said = () => [...box().getByRole("status").querySelectorAll("p")].map((p) => p.textContent);
const unsure = trouble(Reason.Unsure).cause as Report["problem"];
/** told is what Go says at the end, with these lists and nothing in the others. */
const told = (more: Partial<Report>): Report => ({ done: null, already: null, managed: null, unkept: null, meanwhile: null, tied: null, missing: null, rest: null, failed: "", problem: null, ...more });
/** later has Go answer a call when the test says so, with what it would have answered or with something else. */
function later(call: typeof go.DeleteSecrets | typeof go.EnableSecrets) {
  let answer!: (report?: Report | null) => void;
  const real = call.getMockImplementation() as (...asked: unknown[]) => Promise<Report | null>;
  (call as typeof go.DeleteSecrets).mockImplementationOnce((...asked) => new Promise((resolve) => (answer = (report) => resolve(report === undefined ? real(...asked) : report))) as never);
  return (report?: Report | null) => act(async () => answer(report));
}

/** many are so many names that start alike. */
const many = (start: string, n: number) => Array.from({ length: n }, (_, i) => `${start}${String(i).padStart(2, "0")}`);
/** few are the first twelve of some names, and how many more there are. */
const few = (names: string[]) => `${names.slice(0, 12).join(", ")} and ${names.length - 12} more`;
const height = 32; // of a row, as in the style sheet
/** inSight tells whether a row of a list that is so tall is below the head and above the end of the list. */
const inSight = (n: number, tall: number) => n * height >= grid().scrollTop && (n + 2) * height <= grid().scrollTop + tall;
/** secrets are so many of them, in the order of the list. */
const secrets = (n: number) => Array.from({ length: n }, (_, i) => item(Kind.Secret, `secret-${String(i).padStart(3, "0")}`));

/**
 * laid gives the list a height, less that of the bar while there is one, and
 * tells the page of it when the test says so, as a browser does after it has
 * laid the window out. jsdom lays nothing out.
 */
function laid(whole: number, ofBar = 41) {
  const seen = new Set<() => void>();
  const before = globalThis.ResizeObserver;
  globalThis.ResizeObserver = function (measure: () => void) {
    return { observe: () => (seen.add(measure), measure()), disconnect: () => seen.delete(measure) };
  } as unknown as typeof ResizeObserver;
  const tall = () => whole - (bar() ? ofBar : 0);
  Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, get: function (this: HTMLElement) { return this.classList.contains("table") ? tall() : 0; } });
  onTestFinished(() => {
    globalThis.ResizeObserver = before;
    delete (HTMLElement.prototype as { clientHeight?: number }).clientHeight;
  });
  const settle = () => act(async () => seen.forEach((measure) => measure()));
  return { tall, settle, resize: (to: number) => ((whole = to), settle()) };
}

/** some opens payments-prod and selects these rows of it. */
async function some(...names: string[]) {
  const user = await open("payments-prod");
  await pick(user, ...names);
  return user;
}

/** pick selects these rows, and no others. */
async function pick(user: UserEvent, ...names: string[]) {
  await user.click(await row(names[0]));
  await user.keyboard("{Control>}");
  for (const name of names.slice(1)) await user.click(await row(name));
  await user.keyboard("{/Control}");
}

test("several selected rows have a bar below the list, with their number and what can be done with them", async () => {
  const user = await open("payments-prod", "api-token");
  expect(bar()).toBeNull();
  await user.keyboard("{Control>}");
  await user.click(await row("db-password"));
  await user.keyboard("{/Control}");
  expect(within(bar()!).getByText("2 selected")).toBeTruthy();
  expect(bar()!.textContent).toMatch(/^2 selectedCopy/); // all of them are secrets that it is for
  expect(within(bar()!).getAllByRole("button").map((b) => b.getAttribute("aria-label") ?? b.textContent)).toEqual(["Clear selection", ...all]);
  // Tab leads from one button to the next. A toolbar would promise the arrow keys for that.
  expect(screen.queryByRole("toolbar")).toBeNull();
  // The list stays where it is: the bar comes after it, and is hidden with the tab as the list is.
  expect(grid().compareDocumentPosition(bar()!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.getByRole("tabpanel", { name: "payments-prod" }).contains(bar())).toBe(true);
  await user.keyboard("{Shift>}");
  await user.click(await row("signing"));
  await user.keyboard("{/Shift}");
  expect(within(bar()!).getByText("4 selected")).toBeTruthy();
  // One row has its details, and no bar.
  await user.click(await row("pay"));
  expect(bar()).toBeNull();
  expect(screen.getByRole("region", { name: "pay" })).toBeTruthy();
});

// The bar takes its height from the list, and the last rows that could be seen are behind it then.
test("the bar does not cover the row that was selected last", async () => {
  contents["payments-prod"] = secrets(100);
  const lay = laid(320); // the head and nine rows
  const user = await open("payments-prod", "secret-000");
  expect(inSight(8, lay.tall())).toBe(true);
  await user.keyboard("{Control>}");
  await user.click(await row("secret-008"));
  await user.keyboard("{/Control}");
  await lay.settle();
  expect(bar()).toBeTruthy();
  expect(inSight(8, lay.tall())).toBe(true);
  // Nor the row that Shift and an arrow have reached.
  await user.click(await row("secret-009"));
  await lay.settle();
  expect(bar()).toBeNull();
  await user.keyboard("{Shift>}{ArrowDown}{/Shift}");
  await lay.settle();
  expect(selected()).toEqual(["secret-009", "secret-010"]);
  expect(inSight(10, lay.tall())).toBe(true);
  // A row that was out of sight stays there: the list does not turn to it because a window gets smaller.
  grid().scrollTop = 50 * height;
  fireEvent.scroll(grid());
  await lay.resize(240);
  expect(grid().scrollTop).toBe(50 * height);
});

test("the bar clears the selection, and the keyboard is on the list then", async () => {
  const user = await some("api-token", "db-password", "signing");
  expect(button("Clear selection").title).toBe("Clear selection (Esc)");
  await user.click(button("Clear selection"));
  expect(bar()).toBeNull();
  expect(selected()).toEqual([]);
  expect(screen.queryByRole("region")).toBeNull();
  expect(document.activeElement).toBe(grid());
});

// Azure itself looks after the secrets of certificates, and keys and certificates are no secrets.
test("the bar says how many of the selected rows its buttons are for, and they are off if for none", async () => {
  contents["payments-prod"].push(item(Kind.Secret, "left-behind", { managed: true }));
  const user = await open("payments-prod");
  await row("left-behind");
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(bar()!.textContent).toMatch(/^6 selected The buttons are for 3 secrets\.Copy/);
  for (const name of all) expect(off(name), name).toEqual(["false", ""]);
  await pick(user, "signing", "db-password", "pay");
  expect(bar()!.textContent).toMatch(/^3 selected The buttons are for 1 secret\.Copy/);
  expect(within(bar()!).getByText("The buttons are for 1 secret.").title).toBe("Keys, certificates and the secrets of certificates stay as they are.");
  await pick(user, "signing", "left-behind", "pay");
  expect(bar()!.textContent).toMatch(/^3 selected The buttons are for none of them\.Copy/);
  for (const name of all) {
    expect(off(name), name).toEqual(["true", nobody]);
    await user.click(button(name));
  }
  expect(screen.queryByRole("dialog")).toBeNull();
  for (const call of [go.ExportSecrets, go.EnableSecrets, go.DeleteSecrets]) expect(call).not.toHaveBeenCalled();
  expect(selected()).toEqual(["left-behind", "pay", "signing"]);
});

test("the selected secrets go to another vault, in the order of the list, and nothing else", async () => {
  const user = await some("signing", "old-token", "api-token");
  await user.click(button("Copy to a vault…"));
  expect(screen.getByRole("dialog", { name: "Copy 2 secrets from payments-prod" })).toBeTruthy();
  expect(box().getByText(/^The current version of each selected secret goes to the vault that you choose/)).toBeTruthy();
  expect(box().queryByRole("textbox")).toBeNull(); // only one secret that is alone can get another name
  await user.selectOptions(box().getByRole("combobox", { name: "To" }), "sandbox");
  await user.click(box().getByRole("button", { name: "Copy" }));
  expect(go.CopySecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["api-token", "old-token"], "sandbox", "");
  await user.click(await box().findByRole("button", { name: "Done" }));
  expect(selected()).toEqual(["api-token", "old-token", "signing"]);
  // What the whole list is copied with says what it always said.
  await user.click(screen.getByRole("button", { name: "Copy secrets to another vault" }));
  expect(box().getByText(/^The current version of each secret that the list shows goes to the vault that you choose/)).toBeTruthy();
});

test("the selected secrets are saved to a file, and the button above the list still saves all of it", async () => {
  const user = await some("db-password", "api-token", "pay");
  let answer!: () => void;
  const real = go.ExportSecrets.getMockImplementation()!;
  go.ExportSecrets.mockImplementationOnce((...asked) => new Promise((resolve) => (answer = () => resolve(real(...asked)))) as never);
  await user.click(button("Save to a file…"));
  // One file at a time, whichever button has asked for it.
  expect(off("Save to a file…")).toEqual(["true", "Strongroom is saving a file already."]);
  expect(off("Copy to a vault…")).toEqual(["false", ""]);
  await user.click(button("Save to a file…"));
  await user.click(screen.getByRole("button", { name: "Save secrets to a file" }));
  await rightClick(user, await row("api-token"));
  expect([entry("Save 2 secrets to a file…").getAttribute("aria-disabled"), entry("Save 2 secrets to a file…").title]).toEqual(["true", "Strongroom is saving a file already."]);
  await user.click(entry("Save 2 secrets to a file…"));
  await user.keyboard("{Escape}");
  expect(go.ExportSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["api-token", "db-password"]);
  await act(async () => answer());
  await waitFor(() => expect(news()).toMatch(/2 secrets were saved in payments-prod\.csv\. Anyone who can open that file can read them, so delete it when you are done\./));
  expect(off("Save to a file…")).toEqual(["false", ""]);
  expect(selected()).toEqual(["api-token", "db-password", "pay"]);
  await user.click(screen.getByRole("button", { name: "Save secrets to a file" }));
  expect(go.ExportSecrets.mock.lastCall).toEqual(["payments-prod", ["api-token", "db-password", "old-token"]]);
  await waitFor(() => expect(news()).toMatch(/3 secrets were saved/));
  expect(selected()).toEqual(["api-token", "db-password", "pay"]);
});

// The names of the selected rows are certain, whatever else the list would show.
test("what is selected can be saved from a list that is not complete", async () => {
  const items = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (vault, kind, next) => {
    if (kind !== Kind.Secret) return items(vault, kind, next);
    if (!next) return { items: [item(Kind.Secret, "a"), item(Kind.Secret, "b")], next: "2" };
    return new Promise(() => {});
  });
  const user = await some("a", "b");
  expect(screen.getByRole("button", { name: "Save secrets to a file" }).getAttribute("aria-disabled")).toBe("true");
  await user.click(screen.getByRole("button", { name: "Save secrets to a file" }));
  expect(go.ExportSecrets).not.toHaveBeenCalled();
  await user.click(button("Save to a file…"));
  expect(go.ExportSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["a", "b"]);
});

test("several secrets are deleted after one question of Go, and the window says how to get them back", async () => {
  const user = await some("db-password", "api-token", "signing");
  const reads = go.Items.mock.calls.length;
  const answer = later(go.DeleteSecrets);
  await user.click(button("Delete…"));
  await user.click(button("Delete…")); // once is enough
  // Go asks, with the names in the order of the list. The page asks nothing itself.
  expect(go.DeleteSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["api-token", "db-password"]);
  expect(screen.getByRole("dialog", { name: "Delete 2 secrets from payments-prod" })).toBeTruthy();
  expect(said()).toEqual(["Nothing is deleted before you have said yes."]);
  expect(box().queryByText(/so far/)).toBeNull(); // nothing is on its way before the yes
  go.Items.mockImplementation(() => new Promise(() => {})); // it does not take the whole list to see that
  await answer();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(rows()).toEqual(["old-token Disabled", "pay", "signing"]);
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
  const notice = screen.getByText("2 secrets were deleted. For a while they can be brought back.").closest("p")!;
  expect(notice.closest("[role=status]")).toBeTruthy();
  // The selection keeps what is still there, and one row is selected as one is.
  expect(selected()).toEqual(["signing"]);
  expect(bar()).toBeNull();
  expect(document.activeElement).toBe(grid()); // the button that had the keyboard has gone with the bar
  expect(cancelled).not.toContain("DeleteSecrets");
  await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
  expect(screen.getByRole("dialog", { name: "Deleted items in payments-prod" })).toBeTruthy();
});

// It says that they can be brought back, which is not so of one that is back, whichever of them it is. The deleted
// items say so, and no list has to: the lists are still on their way here.
test("once one of several deleted secrets is back, the vault does not go on saying that they were deleted and can be brought back", async () => {
  const all = contents["payments-prod"];
  const lists = go.Items.getMockImplementation()!;
  for (const secret of ["api-token", "db-password"]) {
    contents["payments-prod"] = all;
    go.Items.mockImplementation(lists);
    const user = await some("db-password", "api-token");
    await user.click(button("Delete…"));
    const was = "2 secrets were deleted. For a while they can be brought back.";
    const notice = (await screen.findByText(was)).closest("p")!;
    go.DeletedSecrets.mockResolvedValue([{ name: secret, deleted: days(0), until: days(90), protected: false }]);
    await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
    let answer!: () => void;
    const real = go.RecoverSecret.getMockImplementation()!;
    go.RecoverSecret.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))) as never);
    await user.click(await box().findByRole("button", { name: `Bring ${secret} back` }));
    await user.click(box().getByRole("button", { name: "Close" })); // before it is back
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByText(was), secret).toBeTruthy();
    go.Items.mockImplementation(() => new Promise(() => {}));
    await act(async () => answer());
    expect(screen.getByText(`${secret} is back.`).closest("[role=status]"), secret).toBeTruthy();
    expect(screen.queryByText(was), secret).toBeNull();
    cleanup();
  }
});

// That it is back is not so of a secret that is deleted once more, alone or as one of several.
test("once a secret that is back is deleted again as one of several, the vault does not go on saying that it is back", async () => {
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Secret, "smtp-login"), item(Kind.Secret, "smtp-password")];
  const user = await some("db-password", "api-token");
  await user.click(button("Delete…"));
  const notice = (await screen.findByText("2 secrets were deleted. For a while they can be brought back.")).closest("p")!;
  go.DeletedSecrets.mockResolvedValue([{ name: "api-token", deleted: days(0), until: days(90), protected: false }]);
  await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
  let answer!: () => void;
  const real = go.RecoverSecret.getMockImplementation()!;
  go.RecoverSecret.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))) as never);
  await user.click(await box().findByRole("button", { name: "Bring api-token back" }));
  await user.click(box().getByRole("button", { name: "Close" })); // before it is back
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await act(async () => answer());
  const back = "api-token is back.";
  expect(await screen.findByText(back)).toBeTruthy();
  // Others that are deleted leave it.
  await pick(user, "smtp-login", "smtp-password");
  await user.click(button("Delete…"));
  await screen.findByText("2 secrets were deleted. For a while they can be brought back.");
  expect(screen.getByText(back)).toBeTruthy();
  await pick(user, "old-token", "api-token");
  await user.click(button("Delete…"));
  await screen.findByText("2 secrets were deleted. For a while they can be brought back.");
  expect(screen.queryByText(back)).toBeNull();
});

test("one secret among the selected rows is deleted by its name", async () => {
  const user = await some("pay", "db-password", "signing");
  await user.click(button("Delete…"));
  expect(go.DeleteSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["db-password"]);
  expect(await screen.findByText("db-password was deleted. For a while it can be brought back.")).toBeTruthy();
  expect(within(bar()!).getByText("2 selected")).toBeTruthy();
  expect(selected()).toEqual(["pay", "signing"]);
});

test("several secrets are switched off and on again, and the list shows it", async () => {
  const user = await some("api-token", "db-password", "old-token", "pay");
  // Some are on and one is off, so both can be done.
  expect([off("Switch on"), off("Switch off")]).toEqual([["false", ""], ["false", ""]]);
  const answer = later(go.EnableSecrets);
  await user.click(button("Switch off"));
  expect(go.EnableSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["api-token", "db-password", "old-token"], false);
  expect(screen.getByRole("dialog", { name: "Switch off 3 secrets in payments-prod" })).toBeTruthy();
  expect(said()).toEqual(["Nothing is switched before you have said yes."]);
  await answer();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getByText("3 secrets were switched off.").closest("[role=status]")).toBeTruthy();
  expect(within(screen.getByText("3 secrets were switched off.").closest("p")!).queryByRole("button")).toBeNull(); // nothing was deleted
  await waitFor(() => expect(rows()).toEqual(["api-token Disabled", "db-password Disabled", "old-token Disabled", "pay", "signing"]));
  expect(selected()).toEqual(["api-token", "db-password", "old-token", "pay"]);
  expect([off("Switch on"), off("Switch off")]).toEqual([["false", ""], ["true", "They are all switched off already."]]);
  await user.click(button("Switch off"));
  expect(go.EnableSecrets).toHaveBeenCalledTimes(1);
  await user.click(button("Switch on"));
  expect(go.EnableSecrets).toHaveBeenLastCalledWith("payments-prod", ["api-token", "db-password", "old-token"], true);
  expect(await screen.findByText("3 secrets were switched on.")).toBeTruthy();
  await waitFor(() => expect(rows()).toEqual(["api-token", "db-password", "old-token", "pay", "signing"]));
  expect([off("Switch on"), off("Switch off")]).toEqual([["true", "They are all switched on already."], ["false", ""]]);
  await user.click(button("Switch on"));
  expect(go.EnableSecrets).toHaveBeenCalledTimes(2);
  // One secret among the rows is spoken of as one.
  await pick(user, "signing", "old-token");
  expect(off("Switch on")).toEqual(["true", "It is switched on already."]);
  const one = later(go.EnableSecrets);
  await user.click(button("Switch off"));
  expect(screen.getByRole("dialog", { name: "Switch off 1 secret in payments-prod" })).toBeTruthy();
  await one();
  expect(await screen.findByText("old-token was switched off.")).toBeTruthy();
  await waitFor(() => expect(off("Switch off")).toEqual(["true", "It is switched off already."]));
});

test("a no to the question changes nothing, and nothing is said", async () => {
  const user = await some("api-token", "old-token");
  // What was said about something earlier is not about this.
  await user.click(button("Save to a file…"));
  await waitFor(() => expect(news()).toMatch(/2 secrets were saved/));
  const reads = go.Items.mock.calls.length;
  for (const [name, call] of [["Delete…", go.DeleteSecrets], ["Switch off", go.EnableSecrets], ["Switch on", go.EnableSecrets]] as const) {
    (call as typeof go.DeleteSecrets).mockResolvedValueOnce(null);
    await user.click(button(name));
    await waitFor(() => expect(call).toHaveBeenCalled());
    await waitFor(() => expect(screen.queryByRole("dialog"), name).toBeNull());
    expect(news(), name).not.toMatch(/saved/);
    call.mockClear();
  }
  expect(rows()).toHaveLength(5);
  expect(selected()).toEqual(["api-token", "old-token"]);
  expect(news()).not.toMatch(/were|was/);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(go.Items.mock.calls.length).toBe(reads);
});

// Until the yes, Go only reads the list of the vault and asks. Once it has heard the yes, it says how many secrets there are to change.
test.each([
  ["Delete…", "Nothing is deleted before you have said yes.", "Deleting…"],
  ["Switch off", "Nothing is switched before you have said yes.", "Switching off…"],
  ["Switch on", "Nothing is switched before you have said yes.", "Switching on…"],
])("%s says that nothing is changed before the yes, and what happens after it", async (name, before, then) => {
  const user = await some("api-token", "db-password", "old-token");
  later(name === "Delete…" ? go.DeleteSecrets : go.EnableSecrets);
  await user.click(button(name));
  expect(said()).toEqual([before]);
  await after(600); // Go has said by now how far it is: nowhere
  expect(said()).toEqual([before]);
  go.Creating.mockResolvedValue({ done: 0, of: 2 });
  await after(600);
  expect(said()).toEqual([then]);
});

// Whoever closes the dialog would never hear what was done, and a change that is on its way would be cut off.
test("a change that runs stays in sight, shows how far it is, and ends when people stop it", async () => {
  const user = await some("api-token", "db-password", "old-token");
  const answer = later(go.DeleteSecrets);
  go.Creating.mockResolvedValue({ done: 12, of: 30 });
  await user.click(button("Delete…"));
  expect(await box().findByText("12 of 30 so far.")).toBeTruthy();
  expect(box().getByText("12 of 30 so far.").closest("[role=status]")).toBeNull(); // a screen reader would say every number
  expect(said()).toEqual(["Deleting…"]);
  // The keyboard is not on Stop, where a key that is held down for too long would end it.
  const done = box().getByRole("button", { name: "Done" });
  expect(document.activeElement).toBe(done);
  expect(done.getAttribute("aria-disabled")).toBe("true");
  await user.click(done);
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(false); // Escape
  dialog.close(); // what some browsers do at the second Escape
  fireEvent(dialog, new Event("close"));
  expect(screen.getByRole<HTMLDialogElement>("dialog").open).toBe(true);

  await user.click(box().getByRole("button", { name: "Stop" }));
  await user.click(box().getByRole("button", { name: "Stop" })); // once is enough
  expect(go.StopCreating).toHaveBeenCalledTimes(1);
  expect(said()).toEqual(["Stopping after the secret that is on its way…"]);
  expect(cancelled).not.toContain("DeleteSecrets");
  go.Items.mockImplementation(() => new Promise(() => {}));
  await answer(told({ done: ["api-token"], rest: ["db-password", "old-token"] }));
  expect(said()).toEqual(["1 secret was deleted: api-token.", "You stopped it.", "2 were not tried: db-password, old-token."]);
  expect(box().queryByText(/so far/)).toBeNull();
  expect(box().queryByRole("button", { name: "Stop" })).toBeNull();
  expect(box().queryByRole("alert")).toBeNull();
  // What was deleted has left the list, and the selection with it.
  expect(rows()).toEqual(["db-password", "old-token Disabled", "pay", "signing"]);
  expect(selected()).toEqual(["db-password", "old-token"]);
  // Now there is nothing to lose, and the keyboard is where it ends.
  expect(document.activeElement).toBe(done);
  await user.click(done);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.DeleteSecrets).toHaveBeenCalledTimes(1);
});

// After a deletion that has stopped half way, what the dialog says is the only record of what is gone.
test("a key that is still down when a change ends does not close what the dialog says of it", async () => {
  const user = await some("api-token", "db-password", "old-token");
  const partly = told({ done: ["api-token"], failed: "db-password", rest: ["old-token"], problem: unsure });
  const done = () => box().getByRole("button", { name: "Done" });
  // Enter presses a button when it goes down, and again and again while it is held.
  const enter = (repeat: boolean) => {
    const on = document.activeElement!;
    if (fireEvent.keyDown(on, { key: "Enter", code: "Enter", repeat })) fireEvent.click(on);
  };
  let answer = later(go.EnableSecrets);
  act(() => button("Switch off").focus());
  enter(false);
  expect(document.activeElement).toBe(done());
  enter(true);
  await answer(partly);
  enter(true);
  expect(said()).toHaveLength(3);
  // Once it has come up, it is a new press.
  enter(false);
  expect(screen.queryByRole("dialog")).toBeNull();
  // Space presses a button when it comes up.
  answer = later(go.EnableSecrets);
  await user.click(button("Switch off"));
  await user.keyboard("{ >}");
  await answer(partly);
  await user.keyboard("{/ }");
  expect(said()).toHaveLength(3);
  await user.keyboard(" ");
  expect(screen.queryByRole("dialog")).toBeNull();
  // The way to Stop stays open meanwhile.
  later(go.EnableSecrets);
  await user.click(button("Switch off"));
  await user.tab({ shift: true });
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Stop" }));
});

// Go answers with nothing if people stop it before it could ask them. Nothing was sent then.
test("a change that people stop before the question ends as after a no", async () => {
  const user = await some("api-token", "db-password");
  const answer = later(go.EnableSecrets);
  await user.click(button("Switch off"));
  await user.click(box().getByRole("button", { name: "Stop" }));
  expect(said()).toEqual(["Stopping…"]);
  await answer(null);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(news()).not.toMatch(/were|was/);
  expect(selected()).toEqual(["api-token", "db-password"]);
});

// After the last deletion Go waits until Azure has finished them all, and a stop does not end that.
test("the wait for Azure after the last deletion is not called a deletion", async () => {
  const user = await some("api-token", "db-password");
  const answer = later(go.DeleteSecrets);
  go.Creating.mockResolvedValue({ done: 2, of: 2 });
  await user.click(button("Delete…"));
  await waitFor(() => expect(said()).toEqual(["Waiting for Azure to finish…"]));
  expect(box().getByText("2 of 2 so far.")).toBeTruthy();
  await user.click(box().getByRole("button", { name: "Stop" }));
  expect(said()).toEqual(["Waiting for Azure to finish…"]);
  await answer();
  expect(await screen.findByText(/^2 secrets were deleted\./)).toBeTruthy();
});

test("people hear what was deleted, what was left as it is and why, and what was not tried", async () => {
  const user = await some("api-token", "db-password", "old-token");
  go.DeleteSecrets.mockResolvedValueOnce(told({ done: ["a", "b"], managed: ["c"], unkept: ["d", "e"], meanwhile: ["f"], missing: ["g", "h"], failed: "i", rest: ["j", "k"], problem: unsure }));
  await user.click(button("Delete…"));
  await waitFor(() => expect(said()).toHaveLength(7));
  expect(said()).toEqual([
    "2 secrets were deleted: a, b.",
    "1 belongs to a certificate and stays as it is: c.",
    "2 could not be brought back and stay as they are: d, e.",
    "1 has changed since the question and stays as it is: f.",
    "2 are not in payments-prod any more: g, h.",
    "It stopped at i.",
    "2 were not tried: j, k.",
  ]);
  // Without a clear answer that one may be gone. Nothing was sent twice, and nothing here sends it again.
  expect(box().getByRole("alert").textContent).toBe("It is not clear whether that workedThat secret may be gone. Strongroom does not try again by itself. If it is still in the list in a minute, delete it again.Detailsazure says unsure");
  expect(box().getAllByRole("button").map((b) => b.textContent)).toEqual(["Done"]);
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.DeleteSecrets).toHaveBeenCalledTimes(1);
  expect(news()).not.toMatch(/were deleted/);

  go.DeleteSecrets.mockResolvedValueOnce(told({ done: ["a"], managed: ["b", "c"], unkept: ["d"], meanwhile: ["e", "f"], missing: ["g"], rest: ["h"] }));
  await user.click(button("Delete…"));
  await waitFor(() => expect(said()).toHaveLength(7));
  expect(said()).toEqual([
    "1 secret was deleted: a.",
    "2 belong to certificates and stay as they are: b, c.",
    "1 could not be brought back and stays as it is: d.",
    "2 have changed since the question and stay as they are: e, f.",
    "1 is not in payments-prod any more: g.",
    "You stopped it.",
    "1 was not tried: h.",
  ]);
  expect(box().queryByRole("alert")).toBeNull();
});

test("people hear what was switched, and what was switched so already or cannot be", async () => {
  const user = await some("api-token", "db-password", "old-token");
  go.EnableSecrets.mockResolvedValueOnce(told({ done: ["a", "b", "c"], already: ["d", "e"], managed: ["f"], meanwhile: ["g"], tied: ["h", "i"], missing: ["j"] }));
  await user.click(button("Switch on"));
  await waitFor(() => expect(said()).toHaveLength(6));
  expect(said()).toEqual([
    "3 secrets were switched on: a, b, c.",
    "2 were on already and stay as they are: d, e.",
    "1 belongs to a certificate and stays as it is: f.",
    "1 has changed since the question and stays as it is: g.",
    "2 have two versions from the same second, so it is not clear which is the current one, and stay as they are: h, i.",
    "1 is not in payments-prod any more: j.",
  ]);
  expect(box().queryByRole("alert")).toBeNull();
  await user.click(box().getByRole("button", { name: "Done" }));

  go.EnableSecrets.mockResolvedValueOnce(told({ already: ["a"], tied: ["b"], failed: "c", rest: ["d", "e"], problem: unsure }));
  await user.click(button("Switch off"));
  await waitFor(() => expect(said()).toHaveLength(4));
  // Nobody hears that nothing was switched if that is not certain.
  expect(said()).toEqual([
    "1 was off already and stays as it is: a.",
    "1 has two versions from the same second, so it is not clear which is the current one, and stays as it is: b.",
    "It stopped at c.",
    "2 were not tried: d, e.",
  ]);
  expect(box().getByRole("alert").textContent).toBe("It is not clear whether that workedThat secret may be switched by now. Strongroom does not try again by itself: the list shows whether it is.Detailsazure says unsure");
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(go.EnableSecrets).toHaveBeenCalledTimes(2);

  // Without trouble it is certain. Nobody was asked about these, because none was left to switch.
  go.EnableSecrets.mockResolvedValueOnce(told({ already: ["a", "b"], managed: ["c"] }));
  await user.click(button("Switch off"));
  await waitFor(() => expect(said()).toHaveLength(3));
  expect(said()).toEqual(["No secrets were switched off.", "2 were off already and stay as they are: a, b.", "1 belongs to a certificate and stays as it is: c."]);
});

// One yes is for at most 50 secrets. After a deletion that has stopped half way, nothing else says which of them are gone.
test("the dialog names every secret that a yes was for, and the first of those that were left out before the question", async () => {
  const user = await some("api-token", "db-password", "old-token");
  const [a, b, c, d, e, g] = [many("a", 13), many("b", 12), many("c", 13), many("d", 13), many("e", 50), many("g", 50)];
  go.DeleteSecrets.mockResolvedValueOnce(told({ done: a, managed: b, unkept: c, meanwhile: d, missing: e, failed: "f", rest: g, problem: unsure }));
  await user.click(button("Delete…"));
  await waitFor(() => expect(said()).toHaveLength(7));
  expect(said()).toEqual([
    `13 secrets were deleted: ${a.join(", ")}.`,
    `12 belong to certificates and stay as they are: ${b.join(", ")}.`,
    "13 could not be brought back and stay as they are: c00, c01, c02, c03, c04, c05, c06, c07, c08, c09, c10, c11 and 1 more.",
    `13 have changed since the question and stay as they are: ${d.join(", ")}.`,
    `50 are not in payments-prod any more: ${few(e)}.`,
    "It stopped at f.",
    `50 were not tried: ${g.join(", ")}.`,
  ]);
  await user.click(box().getByRole("button", { name: "Done" }));

  go.EnableSecrets.mockResolvedValueOnce(told({ done: g, already: e, managed: c, tied: a, missing: b }));
  await user.click(button("Switch off"));
  await waitFor(() => expect(said()).toHaveLength(5));
  expect(said()).toEqual([
    `50 secrets were switched off: ${g.join(", ")}.`,
    `50 were off already and stay as they are: ${few(e)}.`,
    `13 belong to certificates and stay as they are: ${few(c)}.`,
    `13 have two versions from the same second, so it is not clear which is the current one, and stay as they are: ${a.join(", ")}.`,
    `12 are not in payments-prod any more: ${b.join(", ")}.`,
  ]);
});

// The line above the list has room for what was done, and not for what was not.
test.each([
  [{ already: ["b"] }, "1 was off already and stays as it is: b."],
  [{ managed: ["b"] }, "1 belongs to a certificate and stays as it is: b."],
  [{ unkept: ["b"] }, "1 could not be brought back and stays as it is: b."],
  [{ meanwhile: ["b"] }, "1 has changed since the question and stays as it is: b."],
  [{ tied: ["b"] }, "1 has two versions from the same second, so it is not clear which is the current one, and stays as it is: b."],
  [{ missing: ["b"] }, "1 is not in payments-prod any more: b."],
  [{ rest: ["b"] }, "1 was not tried: b."],
] as [Partial<Report>, string][])("the dialog stays for one secret that was left as it is: %j", async (left, line) => {
  const user = await some("api-token", "db-password");
  go.EnableSecrets.mockResolvedValueOnce(told({ done: ["a"], ...left }));
  await user.click(button("Switch off"));
  await waitFor(() => expect(said()).toContain(line));
  expect(said()[0]).toBe("1 secret was switched off: a.");
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(news()).not.toMatch(/was switched/);
  // And for a report that names no secret at all, which Go does not make.
  go.EnableSecrets.mockResolvedValueOnce(told({}));
  await user.click(button("Switch off"));
  await waitFor(() => expect(said()).toEqual(["No secrets were switched off."]));
});

test("people hear why Azure has refused one of several, and that a session was left", async () => {
  const user = await some("api-token", "db-password", "old-token");
  const says = async (name: string, call: typeof go.DeleteSecrets | typeof go.EnableSecrets, reason: Reason, alert: RegExp) => {
    (call as typeof go.DeleteSecrets).mockResolvedValueOnce(told({ done: ["a"], failed: "b", rest: ["c"], problem: trouble(reason).cause as Report["problem"] }));
    await user.click(button(name));
    await waitFor(() => expect(said()).toHaveLength(3));
    expect(said().slice(1)).toEqual(["It stopped at b.", "1 was not tried: c."]);
    expect(box().getByRole("alert").textContent, `${name} ${reason}`).toMatch(alert);
    await user.click(box().getByRole("button", { name: "Done" }));
  };
  await says("Delete…", go.DeleteSecrets, Reason.NoRole, /^You may not change secrets here.*Key Vault Secrets Officer/);
  await says("Delete…", go.DeleteSecrets, Reason.NoPolicy, /the permission Delete\./);
  await says("Switch off", go.EnableSecrets, Reason.NoRole, /^You may not change secrets here.*Key Vault Secrets Officer/);
  await says("Switch off", go.EnableSecrets, Reason.NoPolicy, /the permission Set\./);
  await says("Switch on", go.EnableSecrets, Reason.Throttled, /^Azure asks you to slow down/);
  // Whoever signs in to something else has no trouble with a secret.
  go.DeleteSecrets.mockResolvedValueOnce(told({ done: ["a", "b"], rest: ["c", "d"], problem: trouble(Reason.Other, { message: "you have signed in to something else meanwhile" }).cause as Report["problem"] }));
  await user.click(button("Delete…"));
  await waitFor(() => expect(said()).toHaveLength(3));
  expect(said()).toEqual(["2 secrets were deleted: a, b.", "It stopped early.", "2 were not tried: c, d."]);
  expect(box().getByRole("alert").textContent).toMatch(/You have signed in to something else meanwhile/);
});

// Go refuses before it asks, and nothing was sent: more secrets than one question can name, another run, a name that it does not take.
test("what Go refuses closes the dialog, is said in its words, and leaves the selection as it was", async () => {
  const user = await some("api-token", "db-password", "old-token");
  const reads = go.Items.mock.calls.length;
  for (const [name, call, words] of [
    ["Delete…", go.DeleteSecrets, "Strongroom deletes at most 50 secrets at a time, so that its question can name each of them"],
    ["Switch off", go.EnableSecrets, "Strongroom is already copying, importing or changing secrets"],
  ] as const) {
    let refuse!: () => void;
    (call as typeof go.DeleteSecrets).mockImplementationOnce(() => new Promise((_, reject) => (refuse = () => reject(trouble(Reason.Other, { message: words })))) as never);
    await user.click(button(name));
    expect(screen.getByRole("dialog")).toBeTruthy();
    await act(async () => refuse());
    expect(screen.queryByRole("dialog"), name).toBeNull();
    expect(screen.getByRole("alert").textContent, name).toBe(`That did not work${words}`);
    expect(selected()).toEqual(["api-token", "db-password", "old-token"]);
    expect(within(bar()!).getByText("3 selected")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Dismiss" }));
  }
  expect(rows()).toHaveLength(5);
  expect(go.Items.mock.calls.length).toBe(reads);
  expect(news()).not.toMatch(/were|was/);
});

// "That did not work" beside "2 secrets were deleted" would leave people to guess which of the two is true.
test("what Go has refused is not said any more once the next change of several begins", async () => {
  const user = await some("api-token", "db-password");
  const refuse = () => go.DeleteSecrets.mockRejectedValueOnce(trouble(Reason.Other, { message: "Strongroom is already copying, importing or changing secrets" }));
  const alert = () => screen.queryByRole("alert")?.textContent;
  refuse();
  await user.click(button("Delete…"));
  await waitFor(() => expect(alert()).toBe("That did not workStrongroom is already copying, importing or changing secrets"));
  // What something else has said since is not about a change of several, and stays.
  go.OpenPortal.mockRejectedValueOnce(trouble(Reason.Other, { message: "there is no browser" }));
  await user.click(screen.getByRole("button", { name: "Open in the Azure portal" }));
  await waitFor(() => expect(alert()).toBe("That did not workThere is no browser"));
  go.EnableSecrets.mockResolvedValueOnce(null);
  await user.click(button("Switch off"));
  await waitFor(() => expect(go.EnableSecrets).toHaveBeenCalled());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(alert()).toBe("That did not workThere is no browser");
  await user.click(screen.getByRole("button", { name: "Dismiss" }));
  refuse();
  await user.click(button("Delete…"));
  await waitFor(() => expect(alert()).toMatch(/^That did not workStrongroom is already/));
  const answer = later(go.DeleteSecrets);
  await user.click(button("Delete…"));
  expect(alert()).toBeUndefined();
  await answer();
  expect(await screen.findByText(/^2 secrets were deleted\./)).toBeTruthy();
  expect(alert()).toBeUndefined();
});

// The way to Go can break while Go is at it. Nobody knows then how far it has come.
test("a change that ends without an answer of Go has the list read again", async () => {
  const user = await some("api-token", "db-password", "old-token");
  go.DeleteSecrets.mockImplementationOnce(async (vault) => {
    contents[vault] = contents[vault].filter((i) => i.name !== "api-token");
    throw new TypeError("Load failed");
  });
  await user.click(button("Delete…"));
  expect((await screen.findByRole("alert")).textContent).toMatch(/^It is not clear whether that workedAzure may have made the change, or a part of it\. You can safely try again\./);
  expect(screen.queryByRole("dialog")).toBeNull();
  await waitFor(() => expect(rows()).toEqual(["db-password", "old-token Disabled", "pay", "signing"]));
  expect(selected()).toEqual(["db-password", "old-token"]);
});

// A vault that Azure does not list opens when Go says yes to it, and that can be while a change runs in another tab.
test("a change that runs stays in sight when another vault opens meanwhile", async () => {
  go.Settings.mockResolvedValue({ ...(await go.Settings()), pins: ["build-agents"] });
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)) as never);
  const user = await some("api-token", "db-password");
  await user.click(screen.getByRole("button", { name: "build-agents" }));
  const answer = later(go.DeleteSecrets);
  go.Creating.mockResolvedValue({ done: 1, of: 2 });
  await user.click(button("Delete…"));
  await act(async () => allow(true));
  expect(screen.getByRole("tab", { name: "build-agents, not looked at yet" })).toBeTruthy();
  expect(said()).toEqual(["Deleting…"]);
  expect(box().getByRole("button", { name: "Stop" })).toBeTruthy();
  expect(box().getByText("build-agents is open in its tab.")).toBeTruthy();
  expect(cancelled).not.toContain("DeleteSecrets");
  // Nor does the dialog depend on the tab of its vault, which another one can hide.
  expect(screen.getByRole("tabpanel", { name: "payments-prod" }).contains(screen.getByRole("dialog"))).toBe(false);
  await answer(told({ done: ["api-token"], meanwhile: ["db-password"] }));
  expect(said()).toEqual(["1 secret was deleted: api-token.", "1 has changed since the question and stays as it is: db-password."]);
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

// Nobody gets past the dialog to click a tab, but a tab can come to the front in other ways.
test("a change that runs stays in sight when the tab of its vault is hidden", async () => {
  const user = await open("web-prod");
  await user.click(within(screen.getByRole("navigation", { name: "Vaults" })).getByRole("button", { name: "payments-prod" }));
  await pick(user, "api-token", "db-password");
  const answer = later(go.DeleteSecrets);
  await user.click(button("Delete…"));
  fireEvent.click(screen.getByRole("tab", { name: "web-prod" }));
  expect(screen.getByRole("tab", { name: "web-prod" }).getAttribute("aria-selected")).toBe("true");
  expect(screen.getByRole("dialog", { name: "Delete 2 secrets from payments-prod" })).toBeTruthy();
  expect(box().getByRole("button", { name: "Stop" })).toBeTruthy();
  await answer(told({ done: ["api-token"], rest: ["db-password"] }));
  expect(said()).toEqual(["1 secret was deleted: api-token.", "You stopped it.", "1 was not tried: db-password."]);
});

// What Go says and what things are called is text, whatever it looks like.
test("names and messages in a report are never markup", async () => {
  const user = await some("api-token", "db-password");
  go.DeleteSecrets.mockResolvedValueOnce(told({ done: ["<b>a</b>"], failed: "<img src=x>", problem: trouble(Reason.Other, { message: "<i>no</i>" }).cause as Report["problem"] }));
  await user.click(button("Delete…"));
  await waitFor(() => expect(said()).toEqual(["1 secret was deleted: <b>a</b>.", "It stopped at <img src=x>."]));
  expect(box().getByRole("alert").textContent).toContain("<i>no</i>");
  expect(screen.getByRole("dialog").querySelector("b, img, i")).toBeNull();
});

test("a right click on one of several selected rows is about all of them", async () => {
  const user = await some("api-token", "db-password", "signing");
  const one = await row("db-password");
  await rightClick(user, one);
  expect(selected()).toEqual(["api-token", "db-password", "signing"]);
  expect(screen.queryByRole("region")).toBeNull();
  expect(screen.getByRole("menu", { name: "3 selected" })).toBeTruthy();
  expect(entries()).toEqual(offered);
  expect(within(menu()!).getAllByRole("separator")).toHaveLength(3);
  expect(entry("Delete 2 secrets…").className).toBe("danger");
  expect(fireEvent.contextMenu(one)).toBe(false); // the system does not show its own as well
  expect(document.activeElement).toBe(entry("Copy 2 secrets to a vault…"));
  // What the button of the bar would not do now, the entry does not do either, and it says the same about it.
  for (const name of offered) expect([entry(name).getAttribute("aria-disabled"), entry(name).title], name).toEqual(name === "Switch on 2 secrets" ? ["true", "They are all switched on already."] : [name === "Clear selection" ? null : "false", ""]);
  expect(off("Switch on")).toEqual(["true", "They are all switched on already."]);
  await user.click(entry("Switch on 2 secrets"));
  expect(menu()).toBeTruthy();
  expect(go.EnableSecrets).not.toHaveBeenCalled();
});

test("the entries of the menu of several rows do what the buttons of the bar do", async () => {
  const user = await some("api-token", "db-password", "old-token", "pay");
  const three = ["api-token", "db-password", "old-token"];
  const choose = async (name: string) => {
    await rightClick(user, await row("api-token"));
    await user.click(entry(name));
    expect(menu(), name).toBeNull();
  };
  await choose("Copy 3 secrets to a vault…");
  expect(screen.getByRole("dialog", { name: "Copy 3 secrets from payments-prod" })).toBeTruthy();
  expect(box().getByText(/^The current version of each selected secret/)).toBeTruthy();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await choose("Save 3 secrets to a file…");
  expect(go.ExportSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", three);
  await waitFor(() => expect(news()).toMatch(/3 secrets were saved/));
  await choose("Switch off 3 secrets");
  expect(go.EnableSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", three, false);
  expect(await screen.findByText("3 secrets were switched off.")).toBeTruthy();
  await waitFor(() => expect(off("Switch off")[0]).toBe("true"));
  await choose("Switch on 3 secrets");
  expect(go.EnableSecrets).toHaveBeenLastCalledWith("payments-prod", three, true);
  expect(await screen.findByText("3 secrets were switched on.")).toBeTruthy();
  const answer = later(go.DeleteSecrets);
  await choose("Delete 3 secrets…");
  expect(go.DeleteSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", three);
  expect(screen.getByRole("dialog", { name: "Delete 3 secrets from payments-prod" })).toBeTruthy();
  await answer();
  expect(await screen.findByText("3 secrets were deleted. For a while they can be brought back.")).toBeTruthy();
  expect(selected()).toEqual(["pay"]);
});

test("the menu of several rows clears the selection, and the keyboard is on the list then", async () => {
  const user = await some("api-token", "db-password");
  await rightClick(user, await row("api-token"));
  await user.click(entry("Clear selection"));
  expect(menu()).toBeNull();
  expect(selected()).toEqual([]);
  expect(bar()).toBeNull();
  expect(document.activeElement).toBe(grid());
});

// Keys, certificates and the secrets of certificates have nothing that could be done to all of them.
test("without a secret that people look after, the menu of several rows only clears the selection", async () => {
  const user = await some("signing", "pay");
  await rightClick(user, await row("pay"));
  expect(screen.getByRole("menu", { name: "2 selected" })).toBeTruthy();
  expect(entries()).toEqual(["Clear selection"]);
});

test("a right click on a row that is not one of the selected ones selects it alone, and the menu is its own", async () => {
  const user = await some("api-token", "db-password");
  await rightClick(user, await row("old-token"));
  expect(selected()).toEqual(["old-token"]);
  expect(bar()).toBeNull();
  expect(screen.getByRole("menu", { name: "old-token" })).toBeTruthy();
  expect(entries().at(-1)).toBe("Delete secret");
  // Also the row that was taken out of them last, which the keyboard is still on.
  await pick(user, "api-token", "db-password", "old-token", "old-token");
  expect(selected()).toEqual(["api-token", "db-password"]);
  expect(grid().getAttribute("aria-activedescendant")).toBe((await row("old-token")).id);
  await rightClick(user, await row("old-token"));
  expect(selected()).toEqual(["old-token"]);
  expect(screen.getByRole("menu", { name: "old-token" })).toBeTruthy();
});

test.each(["{Shift>}{F10}{/Shift}", "{ContextMenu}"])("%s opens the menu of several selected rows, and Escape closes it before it clears them", async (key) => {
  const user = await some("api-token", "db-password", "signing");
  act(() => grid().focus());
  await user.keyboard(key);
  expect(screen.getByRole("menu", { name: "3 selected" })).toBeTruthy();
  expect(entries()).toEqual(offered);
  expect(document.activeElement).toBe(entry("Copy 2 secrets to a vault…"));
  await user.keyboard("{End}");
  expect(document.activeElement).toBe(entry("Clear selection"));
  await user.keyboard("{Escape}");
  expect(menu()).toBeNull();
  expect(selected()).toEqual(["api-token", "db-password", "signing"]);
  expect(document.activeElement).toBe(grid());
  await user.keyboard("{Escape}");
  expect(selected()).toEqual([]);
});

// Ctrl and A in a list where no row was selected leave the keyboard on none of them.
test("the key for menus opens the menu of all rows, also when the keyboard is on none of them", async () => {
  const user = await open("payments-prod");
  await row("api-token");
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(grid().hasAttribute("aria-activedescendant")).toBe(false);
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(screen.getByRole("menu", { name: "5 selected" })).toBeTruthy();
  expect(entries()[0]).toBe("Copy 3 secrets to a vault…");
});

// Enter in a menu that was about other rows for a moment would do to those what was meant for these.
test("the menu of several rows goes when they are not the same rows any more, and does not come back", async () => {
  const user = await some("api-token", "db-password", "old-token");
  await rightClick(user, await row("api-token"));
  expect(entries()[0]).toBe("Copy 3 secrets to a vault…");
  const whole = contents["payments-prod"];
  contents["payments-prod"] = whole.filter((i) => i.name !== "db-password");
  fireEvent.keyDown(window, { key: "F5" });
  await waitFor(() => expect(screen.queryByRole("row", { name: /^db-password/ })).toBeNull());
  expect(menu()).toBeNull();
  expect(selected()).toEqual(["api-token", "old-token"]);
  // A list that is read again and still has them all leaves the menu where it is.
  await rightClick(user, await row("api-token"));
  expect(entries()[0]).toBe("Copy 2 secrets to a vault…");
  contents["payments-prod"] = whole;
  fireEvent.keyDown(window, { key: "F5" });
  await row("db-password");
  expect(entries()[0]).toBe("Copy 2 secrets to a vault…");
  // Other rows are another selection.
  fireEvent.click(await row("db-password"), { shiftKey: true }); // without the button going down first, so the menu does not close by itself
  expect(selected()).toEqual(["db-password", "old-token"]);
  expect(menu()).toBeNull();
  // Nor is the menu back after another vault has come to the front without a click, as one does that opens late.
  await rightClick(user, await row("old-token"));
  expect(screen.getByRole("menu", { name: "2 selected" })).toBeTruthy();
  fireEvent.click(within(screen.getByRole("navigation", { name: "Vaults" })).getByRole("button", { name: "web-prod" }));
  expect(menu()).toBeNull();
  fireEvent.click(screen.getByRole("tab", { name: "payments-prod" }));
  expect(within(bar()!).getByText("2 selected")).toBeTruthy();
  expect(menu()).toBeNull();
});

// Azure can take a while until new roles work everywhere, and a list that it has let through once can be refused again.
test("the bar goes with the list while the vault waits for Azure, and comes back with it", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await screen.findByText(/You have the roles now/);
  const whole = async (name: string, kind: Kind) => ({ items: contents[name].filter((i) => i.kind === kind), next: "" });
  go.Items.mockReset().mockImplementation(whole);
  await after(10_100);
  await pick(user, "api-token", "db-password");
  expect(within(bar()!).getByText("2 selected")).toBeTruthy();
  expect(news()).toMatch(/2 selected/);
  // Each list gets as far as its first page, so the rows are still known.
  go.Items.mockImplementation(async (name, kind, next) => {
    if (next) throw trouble(Reason.NoRole);
    return { ...(await whole(name, kind)), next: "2" };
  });
  await user.keyboard("{F5}");
  expect(await screen.findByText(/You have the roles now/)).toBeTruthy();
  expect(screen.queryByRole("grid")).toBeNull();
  expect(bar()).toBeNull();
  // Nor does a screen reader hear of rows that nobody can see.
  expect(news()).not.toMatch(/selected/);
  go.Items.mockImplementation(whole);
  await after(10_100);
  expect(selected()).toEqual(["api-token", "db-password"]);
  expect(within(bar()!).getByText("2 selected")).toBeTruthy();
  expect(news()).toMatch(/2 selected/);
});

// Enter in a menu that is back by itself would do to these rows what was meant a while ago.
test("the menu of several rows does not come back with the list after the vault has waited for Azure", async () => {
  const whole = async (name: string, kind: Kind) => ({ items: contents[name].filter((i) => i.kind === kind), next: "" });
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await screen.findByText(/You have the roles now/);
  // The secrets open first. The rest is still refused, so the window looks again every ten seconds.
  go.Items.mockReset().mockImplementation(async (name, kind) => {
    if (kind !== Kind.Secret) throw trouble(Reason.NoRole);
    return whole(name, kind);
  });
  await after(10_100);
  await pick(user, "api-token", "db-password");
  await rightClick(user, await row("api-token"));
  expect(screen.getByRole("menu", { name: "2 selected" })).toBeTruthy();
  // Azure takes it back for a moment.
  go.Items.mockImplementation(async (name, kind, next) => {
    if (next || kind !== Kind.Secret) throw trouble(Reason.NoRole);
    return { ...(await whole(name, kind)), next: "2" };
  });
  await after(10_100);
  expect(screen.queryByRole("grid")).toBeNull();
  expect(menu()).toBeNull();
  go.Items.mockImplementation(whole);
  await after(10_100);
  expect(selected()).toEqual(["api-token", "db-password"]);
  expect(within(bar()!).getByText("2 selected")).toBeTruthy();
  expect(menu()).toBeNull();
});

// Clicks, keys, kinds, orders, searches and lists that are read again, in an order that nobody has thought of.
// It is the same one every time.
test("whatever leads there, Go gets the secrets among the rows that the list shows as selected", async () => {
  let state = 47514; // where it starts decides all that follows
  const random = (n: number) => ((state = (state * 48271) % 2147483647), state % n);
  // Of every five, three secrets, a key and a certificate. Two of the secrets belong to certificates that are not there any more.
  const kinds = [Kind.Secret, Kind.Secret, Kind.Secret, Kind.Key, Kind.Certificate];
  const pool = Array.from({ length: 20 }, (_, i) => item(kinds[i % 5], `${"abc"[i % 3]}${i}`, { managed: i % 10 === 6, enabled: i % 4 !== 0, updated: days(-((i * 7) % 11)) }));
  const own = (name: string) => pool.some((i) => i.name === name && i.kind === Kind.Secret && !i.managed);
  // By what the page draws, and not by roles: asking for those so often takes many times as long.
  const list = () => document.querySelector<HTMLElement>("[role=grid]"); // none while a refusal is all that there is to show
  const drawn = () => [...(list()?.querySelectorAll<HTMLElement>(".rows .row") ?? [])];
  const called = (r: HTMLElement) => r.querySelector(".name > span")!.textContent!;
  const chosen = () => drawn().filter((r) => r.getAttribute("aria-selected") === "true").map(called);
  const press = (label: string) => fireEvent.click(screen.getByRole("button", { name: label }));
  // Twenty rows fit into the list, so a browser has nowhere to scroll it to. jsdom would take any place, and
  // the list would only draw the rows around that.
  Object.defineProperty(HTMLElement.prototype, "scrollTop", { configurable: true, get: () => 0, set: () => {} });
  onTestFinished(() => void delete (HTMLElement.prototype as { scrollTop?: number }).scrollTop);
  contents["payments-prod"] = pool.slice(0, 15);
  await open("payments-prod");
  await after(200);
  let sent = 0;
  for (let step = 0; step < 400; step++) {
    const before = chosen();
    const rows = drawn();
    const one = rows.length ? rows[random(rows.length)] : null;
    const what = random(16);
    let selects = true;
    if (what < 2 && one) fireEvent.click(one);
    else if (what < 6 && one) fireEvent.click(one, { ctrlKey: true });
    else if (what < 8 && one) fireEvent.click(one, { shiftKey: true });
    else if (what === 8 && list()) fireEvent.keyDown(list()!, { key: "a", code: "KeyA", ctrlKey: true });
    else if (what === 9 && list()) fireEvent.keyDown(list()!, { key: ["ArrowDown", "ArrowUp", "End", "Home", "PageDown"][random(5)], shiftKey: true });
    else {
      selects = false;
      if (what === 10) fireEvent.click(within(screen.getByRole("group", { name: "Kind" })).getAllByRole("button")[random(4)]);
      else if (what === 11 && list()) press(["Name", "Updated"][random(2)]);
      else if (what === 12) fireEvent.change(screen.getByRole("searchbox", { name: "Find in payments-prod" }), { target: { value: ["", "", "a", "b", "1"][random(5)] } });
      else if (what === 13) press("Match case");
      else {
        // A list that is read again has other secrets, and one time in five no answer.
        contents["payments-prod"] = pool.filter(() => random(4) > 0);
        if (random(5) === 0) go.Items.mockRejectedValueOnce(trouble(Reason.Unreachable));
        fireEvent.keyDown(window, { key: "F5" });
        if (random(3) === 0) fireEvent.keyDown(window, { key: "F5" }); // so that the first one is out of date
      }
    }
    if (random(3)) await after(200); // or it goes on before the answers are there
    const now = chosen();
    // What has left the list does not come back selected, and nothing else gets selected by itself.
    if (!selects && before.length > 1) expect(before, `step ${step}`).toEqual(expect.arrayContaining(now));
    const bar = document.querySelector<HTMLElement>(".selection");
    expect(!!bar, `step ${step}`).toBe(now.length > 1);
    if (!bar) continue;
    expect(bar.querySelector("b")!.textContent, `step ${step}`).toBe(`${now.length} selected`);
    const wanted = now.filter(own);
    go.DeleteSecrets.mockClear().mockResolvedValueOnce(null); // a no
    fireEvent.click(within(bar).getByRole("button", { name: "Delete…" }));
    if (wanted.length) expect(go.DeleteSecrets.mock.calls, `step ${step}`).toEqual([["payments-prod", wanted]]);
    else expect(go.DeleteSecrets, `step ${step}`).not.toHaveBeenCalled();
    sent += wanted.length ? 1 : 0;
    await act(async () => {});
    expect(screen.queryByRole("dialog")).toBeNull();
  }
  expect(sent).toBeGreaterThan(100); // or it would have tried little
});
