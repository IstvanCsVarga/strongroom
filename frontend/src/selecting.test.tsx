import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createElement } from "react";
import { expect, test, vi } from "vitest";
import { Kind } from "./api";
import { contents, go, item } from "./test/go";
import { open } from "./test/setup";

const grid = () => screen.getByRole("grid", { name: "Contents of payments-prod" });
const row = (name: string) => screen.findByRole("row", { name: new RegExp(`^${name}\\b`) });
const names = (rows: HTMLElement[]) => rows.map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim().replace(" Disabled", ""));
const rows = () => names(screen.queryAllByRole("row").slice(1));
/** selected are the rows that say that they are selected, of those that the list draws. */
const selected = () => names(screen.queryAllByRole("row", { selected: true }));
const details = (name: string) => screen.queryByRole("region", { name });
/** said is how many rows are selected, as a screen reader hears it. */
const said = () => [...within(screen.getByRole("tabpanel", { name: "payments-prod" })).getByRole("status").querySelectorAll("p")].map((p) => p.textContent!).find((text) => text.endsWith(" selected")) ?? "";
const search = () => screen.getByRole<HTMLInputElement>("searchbox", { name: "Find in payments-prod" });
/** at is the row that the keyboard is on. */
const at = () => names([document.getElementById(grid().getAttribute("aria-activedescendant")!)!])[0];

/** holding does something while a key is down. */
async function holding(user: ReturnType<typeof userEvent.setup>, key: string, then: () => Promise<unknown>) {
  await user.keyboard(`{${key}>}`);
  await then();
  await user.keyboard(`{/${key}}`);
}

/**
 * onMac opens payments-prod in a window on a Mac, where ⌘ is the key for what
 * Ctrl does elsewhere. The page asks once which system it is on, when it loads,
 * so this loads it anew, with a made-up Go of its own.
 */
async function onMac() {
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)" });
  vi.resetModules();
  const [{ default: App }, made] = await Promise.all([import("./App"), import("./test/go")]);
  vi.unstubAllGlobals();
  made.reset();
  render(createElement(App));
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  await user.click(await screen.findByRole("button", { name: "payments-prod" }));
  return user;
}

const systems = [
  { system: "Windows and Linux", key: "Control", start: () => open("payments-prod") },
  { system: "a Mac", key: "Meta", start: onMac },
];

test.each(systems)("on $system, $key and a click add a row to the selection and take it out again", async ({ key, start }) => {
  const user = await start();
  await user.click(await row("api-token"));
  expect(details("api-token")).toBeTruthy();
  await holding(user, key, async () => {
    await user.click(await row("old-token"));
    expect(selected()).toEqual(["api-token", "old-token"]);
    // The details would be about one of them, and their buttons would act on one.
    expect(screen.queryByRole("region")).toBeNull();
    await user.click(await row("signing"));
    expect(selected()).toEqual(["api-token", "old-token", "signing"]);
    expect(at()).toBe("signing");
    await user.click(await row("old-token"));
    expect(selected()).toEqual(["api-token", "signing"]);
    expect(screen.queryByRole("region")).toBeNull();
    // The one that is left is selected as one ever is.
    await user.click(await row("signing"));
    expect(selected()).toEqual(["api-token"]);
    expect(details("api-token")).toBeTruthy();
    await user.click(await row("api-token"));
    expect(selected()).toEqual([]);
    expect(screen.queryByRole("region")).toBeNull();
    await user.click(await row("pay"));
    expect(selected()).toEqual(["pay"]);
    await user.click(await row("db-password"));
    expect(selected()).toEqual(["db-password", "pay"]);
  });
  // A click without the key is for one row alone.
  await user.click(await row("signing"));
  expect(selected()).toEqual(["signing"]);
  expect(details("signing")).toBeTruthy();
});

// The key that adds a row on a Mac is the key of the system elsewhere, and a click with it is a click.
test("⌘ and a click on Windows and Linux select one row alone", async () => {
  const user = await open("payments-prod", "api-token");
  await holding(user, "Meta", async () => user.click(await row("old-token")));
  expect(selected()).toEqual(["old-token"]);
  expect(details("old-token")).toBeTruthy();
});

// There it is the other button of the mouse: the menu is asked for when the button
// goes down, and it is about the row under the pointer.
test("Ctrl and a click on a Mac add no row to the selection", async () => {
  const user = await onMac();
  await user.click(await row("api-token"));
  await holding(user, "Meta", async () => user.click(await row("old-token")));
  expect(selected()).toEqual(["api-token", "old-token"]);
  const held = { ctrlKey: true };
  // As WebKit tells the page about it: a click follows when the button comes up, because the system has shown no menu of its own.
  const ctrlClick = (target: Element) => {
    fireEvent.pointerDown(target, held);
    fireEvent.mouseDown(target, held);
    fireEvent.contextMenu(target, held);
    fireEvent.pointerUp(target, held);
    fireEvent.mouseUp(target, held);
    fireEvent.click(target, held);
  };
  // On one of the selected rows the menu is about all of them, and they stay selected.
  ctrlClick(await row("old-token"));
  expect(selected()).toEqual(["api-token", "old-token"]);
  expect(screen.getByRole("menu", { name: "2 selected" })).toBeTruthy();
  ctrlClick(await row("signing"));
  expect(selected()).toEqual(["signing"]);
  expect(screen.getByRole("menu", { name: "signing" })).toBeTruthy();
});

test("Shift and a click select from the row that was selected last to the clicked one", async () => {
  const user = await open("payments-prod", "db-password");
  await holding(user, "Shift", async () => {
    await user.click(await row("signing"));
    expect(selected()).toEqual(["db-password", "old-token", "pay", "signing"]);
    expect(screen.queryByRole("region")).toBeNull();
    expect(at()).toBe("signing");
    // It goes on from the row that it started at, also upwards, and to that row itself.
    await user.click(await row("api-token"));
    expect(selected()).toEqual(["api-token", "db-password"]);
    await user.click(await row("db-password"));
    expect(selected()).toEqual(["db-password"]);
    expect(details("db-password")).toBeTruthy();
    await user.click(await row("old-token"));
    expect(selected()).toEqual(["db-password", "old-token"]);
  });
  // A row that was added or taken out is where the next ones start.
  await holding(user, "Control", async () => user.click(await row("signing")));
  expect(selected()).toEqual(["db-password", "old-token", "signing"]);
  await holding(user, "Shift", async () => user.click(await row("pay")));
  expect(selected()).toEqual(["pay", "signing"]);
  await holding(user, "Control", async () => user.click(await row("api-token")));
  await holding(user, "Control", async () => user.click(await row("api-token")));
  expect(selected()).toEqual(["pay", "signing"]);
  await holding(user, "Shift", async () => user.click(await row("old-token")));
  expect(selected()).toEqual(["api-token", "db-password", "old-token"]);
});

test("without a row to start from, Shift and a click select the clicked row", async () => {
  const user = await open("payments-prod");
  await holding(user, "Shift", async () => user.click(await row("old-token")));
  expect(selected()).toEqual(["old-token"]);
  expect(details("old-token")).toBeTruthy();
});

test("Shift and a click follow the order that the list shows", async () => {
  const user = await open("payments-prod", "pay");
  await user.click(screen.getByRole("button", { name: "Name" }));
  expect(rows()).toEqual(["signing", "pay", "old-token", "db-password", "api-token"]);
  await holding(user, "Shift", async () => user.click(await row("db-password")));
  expect(selected()).toEqual(["pay", "old-token", "db-password"]);
});

test("Shift and the arrows extend the selection from where it started, and Home and End to the ends", async () => {
  const user = await open("payments-prod", "old-token");
  expect(document.activeElement).toBe(grid());
  for (const [key, then, on] of [
    ["{ArrowDown}", ["old-token", "pay"], "pay"],
    ["{ArrowDown}", ["old-token", "pay", "signing"], "signing"],
    ["{ArrowDown}", ["old-token", "pay", "signing"], "signing"], // the list ends there
    ["{ArrowUp}", ["old-token", "pay"], "pay"],
    ["{ArrowUp}", ["old-token"], "old-token"],
    ["{ArrowUp}", ["db-password", "old-token"], "db-password"],
    ["{Home}", ["api-token", "db-password", "old-token"], "api-token"],
    ["{ArrowUp}", ["api-token", "db-password", "old-token"], "api-token"], // the list starts there
    ["{End}", ["old-token", "pay", "signing"], "signing"],
  ] as const) {
    await user.keyboard(`{Shift>}${key}{/Shift}`);
    expect(selected(), key).toEqual(then);
    expect(at(), key).toBe(on);
    expect(!!details("old-token"), key).toBe(then.length === 1);
  }
  // Without Shift an arrow goes on from the row that the keyboard is on, to one row alone.
  await user.keyboard("{ArrowUp}");
  expect(selected()).toEqual(["pay"]);
  expect(details("pay")).toBeTruthy();
  // Nothing to start from: the arrow selects as it does without Shift.
  await user.keyboard("{Escape}{Shift>}{ArrowDown}{/Shift}");
  expect(selected()).toEqual(["signing"]);
});

test("Shift with Page Down and Page Up extends the selection by as many rows as the list has room for", async () => {
  contents["payments-prod"] = Array.from({ length: 100 }, (_, i) => item(Kind.Secret, `secret-${String(i).padStart(3, "0")}`));
  const user = await open("payments-prod", "secret-030");
  await user.keyboard("{Shift>}{PageDown}{/Shift}");
  expect(said()).toBe("24 selected");
  expect(at()).toBe("secret-053");
  // Back to where it started, and as far beyond.
  await user.keyboard("{Shift>}{PageUp}{/Shift}");
  expect(said()).toBe("");
  expect(details("secret-030")).toBeTruthy();
  await user.keyboard("{Shift>}{PageUp}{/Shift}");
  expect(said()).toBe("24 selected");
  expect(at()).toBe("secret-007");
  expect(selected()).toContain("secret-030");
  expect(selected()).not.toContain("secret-031");
});

// Where Shift selects from is the row that the keyboard is on, which Ctrl and A leave as it is.
test("Ctrl and A leave the keyboard on its row, and Shift goes on from there", async () => {
  const user = await open("payments-prod", "db-password");
  await user.keyboard("{Control>}a{/Control}");
  expect(selected()).toHaveLength(5);
  expect(at()).toBe("db-password");
  await user.keyboard("{Shift>}{ArrowDown}{/Shift}");
  expect(selected()).toEqual(["db-password", "old-token"]);
  expect(at()).toBe("old-token");
});

test.each(systems)("on $system, $key and A select all that the list shows", async ({ key, start }) => {
  const user = await start();
  await row("api-token");
  act(() => grid().focus());
  await user.keyboard(`{${key}>}a{/${key}}`);
  expect(selected()).toEqual(["api-token", "db-password", "old-token", "pay", "signing"]);
  expect(screen.queryByRole("region")).toBeNull();
  await user.keyboard("{Escape}");
  expect(selected()).toEqual([]);
  await user.click(screen.getByRole("button", { name: /^Secrets/ }));
  act(() => grid().focus());
  await user.keyboard(`{${key}>}a{/${key}}`);
  expect(selected()).toEqual(["api-token", "db-password", "old-token"]);
  // The browser would select all the text in the window as well.
  expect(fireEvent.keyDown(grid(), { key: "a", code: "KeyA", [key === "Meta" ? "metaKey" : "ctrlKey"]: true })).toBe(false);
  // The other key is not the one, nor is it with another key.
  await user.keyboard("{Escape}");
  expect(fireEvent.keyDown(grid(), { key: "a", code: "KeyA", [key === "Meta" ? "ctrlKey" : "metaKey"]: true })).toBe(true);
  expect(fireEvent.keyDown(grid(), { key: "a", code: "KeyA", [key === "Meta" ? "metaKey" : "ctrlKey"]: true, altKey: true })).toBe(true);
  expect(selected()).toEqual([]);
});

test("Ctrl and A are for the list only while it has the keyboard, and for a field in a field", async () => {
  const user = await open("payments-prod");
  await row("api-token");
  for (const elsewhere of [search(), screen.getByRole("searchbox", { name: "Find a vault" }), screen.getByRole("button", { name: "Refresh" })]) {
    act(() => elsewhere.focus());
    expect(fireEvent.keyDown(elsewhere, { key: "a", code: "KeyA", ctrlKey: true })).toBe(true); // the field selects its own text
    expect(selected()).toEqual([]);
  }
  // What e.key says depends on the script that the keyboard types.
  act(() => grid().focus());
  fireEvent.keyDown(grid(), { key: "ф", code: "KeyA", ctrlKey: true });
  expect(selected()).toHaveLength(5);
  await user.keyboard("{Escape}");
  // One row is all of a list with one row, and it is selected as one is.
  await user.type(search(), "sign");
  await waitFor(() => expect(rows()).toEqual(["signing"]));
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(selected()).toEqual(["signing"]);
  expect(details("signing")).toBeTruthy();
});

// The browser would mark all the text of the dialog, which nobody can do anything with. After a click on that text
// the keyboard is in nothing, and the key goes to the page as a whole.
test.each(systems)("on $system, $key and A in a dialog select the text of a field, and nothing anywhere else", async ({ key, start }) => {
  const user = await start();
  await row("api-token");
  await user.click(screen.getByRole("button", { name: "New secret" }));
  const dialog = screen.getByRole("dialog", { name: "New secret in payments-prod" });
  const [mod, other] = key === "Meta" ? ["metaKey", "ctrlKey"] : ["ctrlKey", "metaKey"];
  const all = (on: Element, more = {}) => fireEvent.keyDown(on, { key: "a", code: "KeyA", [mod]: true, ...more });
  await user.click(within(dialog).getByRole("checkbox", { name: "Expires" }));
  const fields = ["Name", "Value", "Content type"].map((label) => within(dialog).getByLabelText(label));
  for (const field of fields) expect(all(field), field.id).toBe(true); // the field selects its own text
  const elsewhere = [within(dialog).getByRole("button", { name: "Cancel" }), within(dialog).getByRole("checkbox", { name: "Enabled" }), within(dialog).getByLabelText("Expires, date and time"), dialog, document.body];
  for (const [i, there] of elsewhere.entries()) expect(all(there), `${i}`).toBe(false);
  // The list is behind the dialog, and the key is not for it.
  expect(selected()).toEqual([]);
  // The other key is not the one, nor is it with another key.
  expect(fireEvent.keyDown(document.body, { key: "a", code: "KeyA", [other]: true })).toBe(true);
  expect(all(document.body, { altKey: true })).toBe(true);
  expect(all(document.body, { shiftKey: true })).toBe(true);
  if (key === "Control") {
    // What the browser does with it, as far as a test can tell.
    await user.type(fields[0], "smtp-login");
    await user.keyboard("{Control>}a{/Control}");
    expect(fields[0]).toHaveProperty("selectionStart", 0);
    expect(fields[0]).toHaveProperty("selectionEnd", 10);
    await user.click(within(dialog).getByRole("checkbox", { name: "Enabled" }));
    await user.keyboard("{Control>}a{/Control}");
    expect(document.getSelection()!.isCollapsed).toBe(true);
  }
  // It is the dialog's rule, and goes with it.
  await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
  expect(all(document.body)).toBe(true);
});

// The way from the search into the list selects the first row, for the arrows to go on from. That is for a list with nothing selected.
test("going from the search into the list leaves several selected rows as they are", async () => {
  const user = await open("payments-prod");
  await row("api-token");
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(selected()).toHaveLength(5);
  expect(grid().hasAttribute("aria-activedescendant")).toBe(false); // none was selected before, so the keyboard is on no row
  await user.keyboard("{Control>}f{/Control}");
  expect(document.activeElement).toBe(search());
  await user.keyboard("{ArrowDown}");
  expect(document.activeElement).toBe(grid());
  expect(selected()).toHaveLength(5);
});

// It is still the selected one when it comes back to a list that it has left, which rows that were several are not.
test("one row that Shift, or Ctrl and A, select alone is selected as one row is", async () => {
  const user = await open("payments-prod", "db-password");
  await holding(user, "Shift", async () => user.click(await row("db-password")));
  expect(selected()).toEqual(["db-password"]);
  await user.click(screen.getByRole("button", { name: /^Keys/ }));
  expect(rows()).toEqual(["signing"]);
  expect(selected()).toEqual([]);
  await user.click(screen.getByRole("button", { name: /^All/ }));
  expect(selected()).toEqual(["db-password"]);
  // A list with one row has nothing to select several of.
  await user.click(screen.getByRole("button", { name: /^Keys/ }));
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(selected()).toEqual(["signing"]);
  await user.click(screen.getByRole("button", { name: /^Secrets/ }));
  expect(selected()).toEqual([]);
  await user.click(screen.getByRole("button", { name: /^Keys/ }));
  expect(selected()).toEqual(["signing"]);
  expect(details("signing")).toBeTruthy();
});

test("Escape leaves several rows with one press, and only then the search", async () => {
  const user = await open("payments-prod");
  await user.type(search(), "token");
  await waitFor(() => expect(rows()).toEqual(["api-token", "old-token"]));
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(selected()).toEqual(["api-token", "old-token"]);
  await user.keyboard("{Escape}");
  expect(selected()).toEqual([]);
  expect(search().value).toBe("token");
  // However they were selected.
  await user.click(await row("api-token"));
  await holding(user, "Shift", async () => user.click(await row("old-token")));
  await user.keyboard("{Escape}");
  expect(selected()).toEqual([]);
  expect(search().value).toBe("token");
  await user.keyboard("{Escape}");
  expect(search().value).toBe("");
});

test("a screen reader hears that the list takes several rows, which they are and how many", async () => {
  const user = await open("payments-prod", "api-token");
  expect(grid().getAttribute("aria-multiselectable")).toBe("true");
  expect(said()).toBe("");
  await holding(user, "Control", async () => user.click(await row("old-token")));
  expect(said()).toBe("2 selected");
  expect(screen.getAllByRole("row").slice(1).map((r) => r.getAttribute("aria-selected"))).toEqual(["true", "false", "true", "false", "false"]);
  // The keyboard is on one of them, and only that one is marked for it.
  expect(screen.getAllByRole("row").slice(1).map((r) => r.dataset.active)).toEqual([undefined, undefined, "true", undefined, undefined]);
  await holding(user, "Control", async () => user.click(await row("pay")));
  expect(said()).toBe("3 selected");
  await holding(user, "Control", async () => user.click(await row("pay")));
  await holding(user, "Control", async () => user.click(await row("old-token")));
  expect(said()).toBe("");
});

// Nobody acts on what they cannot see.
test("what leaves the list leaves the selection, and does not come back with it", async () => {
  const user = await open("payments-prod");
  await row("api-token");
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(said()).toBe("5 selected");
  // Another kind.
  await user.click(screen.getByRole("button", { name: /^Secrets/ }));
  expect(selected()).toEqual(["api-token", "db-password", "old-token"]);
  expect(said()).toBe("3 selected");
  await user.click(screen.getByRole("button", { name: /^All/ }));
  expect(rows()).toHaveLength(5);
  expect(selected()).toEqual(["api-token", "db-password", "old-token"]);
  // A list that was read again.
  const all = contents["payments-prod"];
  contents["payments-prod"] = all.filter((i) => i.name !== "db-password");
  fireEvent.keyDown(window, { key: "F5" });
  await waitFor(() => expect(rows()).toHaveLength(4));
  expect(selected()).toEqual(["api-token", "old-token"]);
  expect(said()).toBe("2 selected");
  contents["payments-prod"] = all;
  fireEvent.keyDown(window, { key: "F5" });
  await waitFor(() => expect(rows()).toHaveLength(5));
  expect(selected()).toEqual(["api-token", "old-token"]);
  // A search that finds something else than before, without a word typed.
  await user.type(search(), "o");
  await waitFor(() => expect(rows()).toEqual(["api-token", "db-password", "old-token"]));
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(said()).toBe("3 selected");
  go.FindItems.mockResolvedValue(["secret/api-token", "secret/old-token"]);
  await user.click(screen.getByRole("button", { name: "Match case" }));
  await waitFor(() => expect(rows()).toEqual(["api-token", "old-token"]));
  expect(said()).toBe("2 selected");
  // The one that is left of several is selected as one is.
  go.FindItems.mockResolvedValue(["secret/old-token"]);
  await user.click(screen.getByRole("button", { name: "Regular expression" }));
  await waitFor(() => expect(rows()).toEqual(["old-token"]));
  expect(selected()).toEqual(["old-token"]);
  expect(details("old-token")).toBeTruthy();
  expect(said()).toBe("");
});

// Somebody who takes a row out again is about to click the next one.
test("the list stays where it is when one row is left of several", async () => {
  contents["payments-prod"] = Array.from({ length: 100 }, (_, i) => item(Kind.Secret, `secret-${String(i).padStart(3, "0")}`));
  const user = await open("payments-prod", "secret-000");
  const far = 50 * 32; // rows, each as high as the style sheet has them
  grid().scrollTop = far;
  fireEvent.scroll(grid());
  await holding(user, "Control", async () => {
    await user.click(await row("secret-055"));
    await user.click(await row("secret-055"));
  });
  expect(details("secret-000")).toBeTruthy();
  expect(grid().scrollTop).toBe(far);
  // Nor does it move when the list is read again, and the other row is not in it any more.
  await holding(user, "Control", async () => user.click(await row("secret-055")));
  await user.unhover(await row("secret-055")); // or the list would hold on to the row under the pointer
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "secret-055");
  fireEvent.keyDown(window, { key: "F5" });
  await waitFor(() => expect(screen.queryByRole("row", { name: /^secret-055/ })).toBeNull());
  expect(details("secret-000")).toBeTruthy();
  expect(grid().scrollTop).toBe(far);
  // A row that was not selected is still turned to, as the one of an address is.
  await holding(user, "Control", async () => user.click(await row("secret-056")));
  await user.click(screen.getByRole("searchbox", { name: "Find a vault" }));
  await user.paste("https://payments-prod.vault.azure.net/secrets/secret-090");
  await user.keyboard("{Enter}");
  await waitFor(() => expect(details("secret-090")).toBeTruthy());
  expect(at()).toBe("secret-090");
  expect(grid().scrollTop).toBeGreaterThan(far);
});

// What was selected is not what the user is looking for now, as with one row.
test("typing into the search starts over with nothing selected", async () => {
  const user = await open("payments-prod", "api-token");
  await holding(user, "Shift", async () => user.click(await row("old-token")));
  expect(selected()).toHaveLength(3);
  await user.type(search(), "o");
  await waitFor(() => expect(rows()).toEqual(["api-token", "db-password", "old-token"]));
  expect(selected()).toEqual([]);
  expect(said()).toBe("");
});

// The address of an item is what the user turns to then.
test("an address selects its item alone", async () => {
  const user = await open("payments-prod", "api-token");
  await holding(user, "Shift", async () => user.click(await row("old-token")));
  await user.click(screen.getByRole("searchbox", { name: "Find a vault" }));
  await user.paste("https://payments-prod.vault.azure.net/keys/signing");
  await user.keyboard("{Enter}");
  await waitFor(() => expect(details("signing")).toBeTruthy());
  expect(selected()).toEqual(["signing"]);
});

test("a selection of thousands of rows draws no more of them than one row does", async () => {
  contents["payments-prod"] = Array.from({ length: 5000 }, (_, i) => item(Kind.Secret, `secret-${String(i).padStart(4, "0")}`));
  const user = await open("payments-prod");
  await screen.findByRole("button", { name: "All 5,000" });
  const drawn = rows().length;
  expect(drawn).toBeLessThan(80);
  act(() => grid().focus());
  await user.keyboard("{Control>}a{/Control}");
  expect(said()).toBe("5,000 selected");
  expect(rows()).toHaveLength(drawn);
  expect(selected()).toHaveLength(drawn);
  // The keyboard reaches all of them, and the list goes along.
  await user.keyboard("{Escape}{ArrowDown}{ArrowDown}{Shift>}{End}{/Shift}");
  expect(said()).toBe("4,999 selected");
  expect(at()).toBe("secret-4999");
  expect(rows().length).toBeLessThan(80);
  await user.keyboard("{Shift>}{ArrowUp}{ArrowUp}{/Shift}");
  expect(said()).toBe("4,997 selected");
  expect(at()).toBe("secret-4997");
  expect((await row("secret-4998")).getAttribute("aria-selected")).toBe("false");
});
