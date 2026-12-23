import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { createElement } from "react";
import { expect, onTestFinished, test, vi } from "vitest";
import { Kind, Reason, type State } from "./api";
import { Menu } from "./Menu";
import { ada, contents, days, go, item, next, trouble, vault as listed } from "./test/go";
import { begun, later, open, start } from "./test/setup";

const settings = { theme: "system", clipboardSeconds: 30, pins: [] as string[], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" } };

/** rightClick presses the other button of the mouse, at a place in the window if one is given. */
const rightClick = (user: UserEvent, target: Element, coords?: { clientX: number; clientY: number }) => user.pointer({ keys: "[MouseRight]", target, coords });
const menu = () => screen.queryByRole("menu");
const entries = () => within(screen.getByRole("menu")).getAllByRole("menuitem").map((e) => e.textContent);
const entry = (name: string) => within(screen.getByRole("menu")).getByRole("menuitem", { name });
const tab = (name: string) => screen.getByRole("tab", { name });
const tabs = () => screen.queryAllByRole("tab").map((t) => `${t.textContent}${t.getAttribute("aria-selected") === "true" ? " (open)" : ""}`);
const focused = () => document.activeElement;
const vault = (name: string) => within(screen.getByRole("navigation", { name: "Vaults" })).getByRole("button", { name });
const status = () => within(screen.getByRole("complementary", { name: "Clipboard" })).getByRole("status").textContent;
const row = (name: string) => screen.findByRole("row", { name: new RegExp(`^${name}\\b`) });
const details = (name: string) => screen.queryByRole("region", { name });
const grid = () => screen.getByRole("grid", { name: "Contents of payments-prod" });
const older = "1".repeat(32);
const place = () => [menu()!.style.left, menu()!.style.top];

/**
 * measure gives the window a layout, which jsdom has none of: every element is
 * 200 by 100, and what the keyboard can ask for a menu of is at a place of its own.
 */
function measure() {
  const places = { "[role=tab]": [300, 108], ".vault": [16, 90], "[role=row]": [240, 180], "[role=grid]": [240, 600] };
  return vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    const [left, bottom] = Object.entries(places).find(([what]) => this.matches(what))?.[1] ?? [0, 100];
    return { left, top: bottom - 100, right: left + 200, bottom, width: 200, height: 100, x: left, y: bottom - 100, toJSON: () => "" };
  });
}

/**
 * ctrlClick is the other way to a right click on a Mac, as WebKit tells the page
 * about it: the menu is asked for when the button goes down, and a click follows
 * when it comes up, because the system has shown no menu of its own.
 */
function ctrlClick(target: Element) {
  const held = { ctrlKey: true };
  fireEvent.pointerDown(target, held);
  fireEvent.mouseDown(target, held);
  fireEvent.contextMenu(target, held);
  fireEvent.pointerUp(target, held);
  fireEvent.mouseUp(target, held);
  fireEvent.click(target, held);
}

/** slowly holds the versions of the first item back until it is called. */
function slowly() {
  let arrive!: () => void;
  const real = go.Versions.getMockImplementation()!;
  go.Versions.mockImplementationOnce((...args) => new Promise((resolve) => (arrive = () => resolve(real(...args)))) as never);
  return async () => {
    await waitFor(() => expect(go.Versions).toHaveBeenCalled());
    await act(async () => arrive());
  };
}

/** three opens three vaults. The last one is the one that shows. */
async function three() {
  const user = await open("payments-prod");
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await user.click(screen.getByRole("button", { name: "sandbox" }));
  return user;
}

test("a right click on a tab offers to close it, and does not go there", async () => {
  const user = await three();
  await rightClick(user, tab("payments-prod"));
  expect(screen.getByRole("menu", { name: "payments-prod" })).toBeTruthy();
  expect(entries()).toEqual(["Close", "Close the others"]);
  expect(tabs()).toEqual(["payments-prod", "web-prod", "sandbox (open)"]);
  expect(fireEvent.contextMenu(tab("payments-prod"))).toBe(false); // the system does not show its own as well
  await user.click(entry("Close"));
  expect(menu()).toBeNull();
  expect(tabs()).toEqual(["web-prod", "sandbox (open)"]);
});

test("the other tabs can be closed at once, and the one that is left shows", async () => {
  const user = await three();
  await rightClick(user, tab("web-prod"));
  await user.click(entry("Close the others"));
  expect(tabs()).toEqual(["web-prod (open)"]);
  // There are no others now, and the tab that shows has a shortcut for closing.
  await rightClick(user, tab("web-prod"));
  expect(entries()).toEqual(["CloseCtrl+W"]);
  expect(entry("Close")).toBeTruthy(); // the shortcut is not a part of its name
  await user.click(entry("Close"));
  expect(tabs()).toEqual([]);
});

test("closing the tab that shows from its menu shows the one that takes its place", async () => {
  const user = await three();
  await user.click(tab("web-prod"));
  await rightClick(user, tab("web-prod"));
  await user.click(entry("Close"));
  expect(tabs()).toEqual(["payments-prod", "sandbox (open)"]);
  // Nothing takes the place of the last one, so the one before it shows.
  await rightClick(user, tab("sandbox"));
  await user.click(entry("Close"));
  expect(tabs()).toEqual(["payments-prod (open)"]);
});

test.each(["{Shift>}{F10}{/Shift}", "{ContextMenu}"])("%s opens the menu of the tab that has the keyboard, and the keys move in it", async (key) => {
  const user = await three();
  tab("sandbox").focus();
  await user.keyboard("{ArrowLeft}"); // to web-prod, which does not show
  expect(focused()).toBe(tab("web-prod"));
  await user.keyboard("{F10}"); // which alone is no key for a menu
  expect(menu()).toBeNull();
  await user.keyboard(key);
  expect(screen.getByRole("menu", { name: "web-prod" })).toBeTruthy();
  expect(focused()).toBe(entry("Close"));
  for (const [pressed, there] of [
    ["{ArrowDown}", "Close the others"],
    ["{ArrowDown}", "Close"], // around
    ["{ArrowUp}", "Close the others"],
    ["{Home}", "Close"],
    ["{End}", "Close the others"],
  ]) {
    await user.keyboard(pressed);
    expect(focused(), pressed).toBe(entry(there));
  }
  // None of these keys is for what is behind the menu: Delete would close a tab, and the arrows go to another.
  await user.keyboard("{Delete}{Backspace}{ArrowLeft}{Control>}w{/Control}");
  expect(tabs()).toEqual(["payments-prod", "web-prod", "sandbox (open)"]);
  expect(focused()).toBe(entry("Close the others"));
  await user.keyboard("{Escape}");
  expect(menu()).toBeNull();
  expect(tabs()).toEqual(["payments-prod", "web-prod", "sandbox (open)"]);
  expect(focused()).toBe(tab("web-prod"));
});

// As in a menu of the system. An entry that does nothing now is no other than the rest, as for the arrows.
test("a letter goes to the next entry that starts with it, and around", async () => {
  const versions = slowly();
  const user = await open("payments-prod");
  await rightClick(user, await row("db-password"));
  expect(entries()).toEqual(["Copy valueCtrl+Shift+C", "Show value", "Copy name", "Copy address", "New version", "Edit", "Copy to a vault…", "Open in the Azure portal", "Delete secret"]);
  expect(focused()).toBe(entry("Copy value"));
  for (const [typed, there] of [
    ["c", "Copy name"],
    ["c", "Copy address"],
    ["C", "Copy to a vault…"], // in any case
    ["c", "Copy value"], // around
    ["d", "Delete secret"],
    ["d", "Delete secret"], // the only one
    ["o", "Open in the Azure portal"],
    ["x", "Open in the Azure portal"], // none starts with it
    ["2", "Open in the Azure portal"],
    ["e", "Edit"],
    ["n", "New version"],
    ["s", "Show value"],
  ]) {
    await user.keyboard(typed);
    expect(focused(), typed).toBe(entry(there));
  }
  expect(entry("Edit").getAttribute("aria-disabled")).toBe("true"); // which the letter has gone to all the same
  // A keyboard that types another script has the same keys.
  fireEvent.keyDown(focused()!, { key: "с", code: "KeyC" });
  expect(focused()).toBe(entry("Copy name"));
  // With Ctrl, ⌘ or Alt it is no letter. Space and Enter press, as before.
  await user.keyboard("{Control>}d{/Control}{Meta>}d{/Meta}{Alt>}d{/Alt}");
  expect(focused()).toBe(entry("Copy name"));
  // None of it was for anything but the menu.
  expect(menu()).toBeTruthy();
  expect((await row("db-password")).getAttribute("aria-selected")).toBe("true");
  expect(screen.getByRole<HTMLInputElement>("searchbox", { name: "Find in payments-prod" }).value).toBe("");
  expect(go.Copy).not.toHaveBeenCalled();
  expect(go.DeleteSecret).not.toHaveBeenCalled();
  await versions();
  await user.keyboard("o ");
  expect(menu()).toBeNull();
  expect(go.OpenPortal).toHaveBeenCalledExactlyOnceWith("payments-prod", Kind.Secret, "db-password");
});

// A key that is held down sends the letter again and again, and so do the arrows.
test("a letter only moves in the menu, and what it goes to is chosen with Enter", async () => {
  const user = await three();
  const letters: string[] = [];
  const heard = (e: KeyboardEvent) => letters.push(e.key);
  window.addEventListener("keydown", heard);
  onTestFinished(() => window.removeEventListener("keydown", heard));
  await rightClick(user, tab("web-prod"));
  expect(entries()).toEqual(["Close", "Close the others"]);
  await user.keyboard("c");
  expect(focused()).toBe(entry("Close the others"));
  expect(tabs()).toEqual(["payments-prod", "web-prod", "sandbox (open)"]);
  expect(letters).toEqual([]); // nothing behind the menu has heard it
  await user.keyboard("c{Enter}");
  expect(tabs()).toEqual(["payments-prod", "sandbox (open)"]);
});

// Some keys are called by a word, and a keyboard can have one for Delete, Copy, New, Open or Close. Such a word is
// no letter. Taken for letters, Delete would go to the entry that deletes, and Enter would be all that is left to do.
test("a key that is called by a word is not what somebody types", async () => {
  const user = await open("payments-prod");
  await rightClick(user, await row("db-password"));
  expect(focused()).toBe(entry("Copy value"));
  await user.keyboard("{ArrowDown}");
  for (const key of ["Delete", "Backspace", "Copy", "New", "Open", "Edit", "Show", "Clear", "Dead", "Process", "Unidentified", "F5"]) {
    fireEvent.keyDown(focused()!, { key });
    expect(focused(), key).toBe(entry("Show value"));
  }
  expect(menu()).toBeTruthy();
  expect(go.DeleteSecret).not.toHaveBeenCalled();
  await user.keyboard("{Escape}");
  // Nor in the menu of a tab, where Delete closes the tab when no menu is open.
  await rightClick(user, tab("payments-prod"));
  for (const key of ["Close", "Delete"]) fireEvent.keyDown(focused()!, { key });
  expect(menu()).toBeTruthy();
  expect(tabs()).toEqual(["payments-prod (open)"]);
});

test.each(["{Enter}", " "])("the key %j chooses", async (key) => {
  const user = await three();
  tab("sandbox").focus();
  await user.keyboard("{Shift>}{F10}{/Shift}{End}");
  expect(focused()).toBe(entry("Close the others"));
  await user.keyboard(key);
  expect(menu()).toBeNull();
  expect(tabs()).toEqual(["sandbox (open)"]);
  expect(focused()).toBe(tab("sandbox"));
});

test("Tab closes the menu and leaves the keyboard where it was", async () => {
  const user = await three();
  tab("sandbox").focus();
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(focused()).toBe(entry("Close"));
  await user.tab();
  expect(menu()).toBeNull();
  expect(focused()).toBe(tab("sandbox"));
  // And so does Tab the other way.
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(focused()).toBe(entry("Close"));
  await user.tab({ shift: true });
  expect(menu()).toBeNull();
  expect(focused()).toBe(tab("sandbox"));
});

test("the pointer moves in the menu as the keys do", async () => {
  const user = await three();
  await rightClick(user, tab("web-prod"));
  await user.hover(entry("Close the others"));
  expect(focused()).toBe(entry("Close the others"));
  await user.keyboard("{ArrowUp}");
  expect(focused()).toBe(entry("Close"));
});

// What had the keyboard gets it back, and that can be nothing at all.
test("after a menu the keyboard is where it was before", async () => {
  const user = await three();
  const search = screen.getByRole("searchbox", { name: "Find in sandbox" });
  search.focus();
  fireEvent.contextMenu(tab("web-prod")); // which is no click, so the field keeps the keyboard until the menu takes it
  expect(focused()).toBe(entry("Close"));
  await user.keyboard("{Escape}");
  expect(focused()).toBe(search);
  search.blur();
  expect(focused()).toBe(document.body);
  fireEvent.contextMenu(tab("web-prod"));
  await user.keyboard("{Escape}");
  await later(50);
  expect(menu()).toBeNull();
  expect(focused()).toBe(document.body);
});

test("a menu closes when something else gets the attention, and does nothing then", async () => {
  const user = await three();
  const again = async () => {
    await rightClick(user, tab("web-prod"));
    expect(menu()).toBeTruthy();
    await later(50); // what has scrolled the tab into view is over
  };
  const table = screen.getByRole("grid", { name: "Contents of sandbox" });
  for (const [what, away] of [
    ["a click elsewhere", () => user.click(screen.getByRole("heading", { name: "sandbox" }))],
    ["a right click elsewhere", () => rightClick(user, screen.getByRole("heading", { name: "sandbox" }))],
    ["a right click without the button going down first", async () => void fireEvent.contextMenu(table)],
    ["scrolling", async () => void fireEvent.scroll(table)],
    ["another window", async () => void fireEvent.blur(window)],
    ["another size of the window", async () => void fireEvent(window, new Event("resize"))],
    ["a dialog", async () => void fireEvent.keyDown(window, { key: ",", ctrlKey: true })],
  ] as const) {
    await again();
    await away();
    await waitFor(() => expect(menu(), what).toBeNull());
    expect(tabs(), what).toEqual(["payments-prod", "web-prod", "sandbox (open)"]);
  }
  expect(screen.getByRole("dialog", { name: "Settings" })).toBeTruthy();
});

// A right click on a row selects it, and the list may have to move for that. That
// is not the scrolling that closes a menu.
test("what scrolls while a menu opens does not close it, and what scrolls later does", async () => {
  const user = await three();
  const table = screen.getByRole("grid", { name: "Contents of sandbox" });
  let drawn = () => {}; // the next time that the window is drawn
  const frames = vi.spyOn(globalThis, "requestAnimationFrame").mockImplementation((then) => {
    drawn = () => then(0);
    return 0;
  });
  await rightClick(user, tab("web-prod"));
  fireEvent.scroll(table);
  expect(menu()).toBeTruthy();
  drawn();
  // A small window has no room for all of a menu. Then the menu scrolls, and that takes it nowhere.
  fireEvent.scroll(menu()!);
  await later(50);
  expect(menu()).toBeTruthy();
  fireEvent.scroll(table);
  await waitFor(() => expect(menu()).toBeNull());
  frames.mockRestore();
});

test("only one menu is open at a time", async () => {
  const user = await three();
  await rightClick(user, tab("web-prod"));
  await rightClick(user, tab("payments-prod"));
  expect(screen.getAllByRole("menu").map((m) => m.getAttribute("aria-label"))).toEqual(["payments-prod"]);
  expect(focused()).toBe(entry("Close"));
  // Also if the button of the mouse did not go down first, as when a key of the keyboard stands for it.
  fireEvent.contextMenu(tab("sandbox"));
  expect(screen.getAllByRole("menu").map((m) => m.getAttribute("aria-label"))).toEqual(["sandbox"]);
  expect(focused()).toBe(entry("Close"));
  // And if the keyboard asks for one elsewhere: it has left the first one by then.
  vault("web-prod").focus();
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(screen.getAllByRole("menu").map((m) => m.getAttribute("aria-label"))).toEqual(["web-prod"]);
  expect(focused()).toBe(entry("Open"));
});

// A vault that Go asks the user about opens once they have said yes, and takes the
// keyboard then. A menu that stayed would get no key any more, not even Escape.
test("a menu closes when the keyboard goes elsewhere, and leaves it there", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  const user = await three();
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)));
  await user.click(vault("build-agents"));
  await rightClick(user, tab("web-prod"));
  expect(focused()).toBe(entry("Close"));
  await act(async () => allow(true));
  expect(tabs()).toEqual(["payments-prod", "web-prod", "sandbox", "build-agents (open)"]);
  expect(menu()).toBeNull();
  expect(focused()).toBe(screen.getByRole("searchbox", { name: "Find in build-agents" }));
});

// Its entries would be about nothing, and the others are all the tabs that are left.
test("the menu of a tab goes with its tab", async () => {
  const user = await three();
  await rightClick(user, tab("web-prod"));
  expect(entries()).toEqual(["Close", "Close the others"]);
  // The middle button, which has not gone down first, so nothing else closes the menu.
  fireEvent(tab("web-prod"), new MouseEvent("auxclick", { button: 1, bubbles: true }));
  expect(tabs()).toEqual(["payments-prod", "sandbox (open)"]);
  expect(menu()).toBeNull();
  // Nor is it back with the vault, however that opens.
  fireEvent.click(vault("web-prod"));
  expect(tabs()).toEqual(["payments-prod", "sandbox", "web-prod (open)"]);
  expect(menu()).toBeNull();
});

// Its entries would be about a vault that the list does not show, and the first one would open it.
test("the menu of a vault goes with its vault, and does not come back with it", async () => {
  // The list is read again after a sign-in, which can take long. A click on what asks for one would close the menu.
  let arrive!: (s: State) => void;
  go.Items.mockRejectedValue(trouble(Reason.OtherUser));
  go.UseCLI.mockImplementation(() => new Promise((resolve) => (arrive = resolve)));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Continue with that account" }));
  await rightClick(user, vault("web-prod"));
  expect(screen.getByRole("menu", { name: "web-prod" })).toBeTruthy();
  go.Vaults.mockResolvedValue([listed("payments-prod", "Production"), listed("sandbox", "Development")]);
  await act(async () => arrive(next(ada)));
  await waitFor(() => expect(screen.queryByRole("button", { name: "web-prod" })).toBeNull());
  expect(vault("sandbox")).toBeTruthy();
  expect(menu()).toBeNull();
  expect(screen.getByRole("navigation", { name: "Vaults" }).contains(focused())).toBe(true); // the keyboard goes on nearby
  // What a search finds can come after the menu of a vault that it leaves out. On a Mac a click gives the
  // keyboard to no button, so it can be on nothing before the menu has it, and on nothing again afterwards.
  let find!: (names: string[]) => void;
  go.FindVaults.mockImplementationOnce(() => new Promise((resolve) => (find = resolve)));
  const search = screen.getByRole("searchbox", { name: "Find a vault" });
  await user.type(search, "pay");
  await waitFor(() => expect(go.FindVaults).toHaveBeenCalled());
  search.blur();
  fireEvent.contextMenu(vault("sandbox"));
  expect(focused()).toBe(entry("Open"));
  await act(async () => find(["payments-prod"]));
  expect(screen.queryByRole("button", { name: "sandbox" })).toBeNull();
  expect(menu()).toBeNull();
  // The vault is back when the search is over. Its menu is not.
  fireEvent.change(search, { target: { value: "" } });
  expect(vault("sandbox")).toBeTruthy();
  await later(50);
  expect(menu()).toBeNull();
  expect(tabs()).toEqual(["payments-prod (open)"]);
});

// What a menu offers can change while it is open. A menu without the keyboard would get no key any more, not even Escape.
test("when the entry that has the keyboard goes away, a neighbour of it gets the keyboard", async () => {
  const user = await three();
  tab("sandbox").focus();
  await user.keyboard("{Shift>}{F10}{/Shift}{End}");
  expect(focused()).toBe(entry("Close the others"));
  // The middle button, which has not gone down first, so nothing else closes the menu.
  for (const other of ["payments-prod", "web-prod"]) fireEvent(tab(other), new MouseEvent("auxclick", { button: 1, bubbles: true }));
  expect(tabs()).toEqual(["sandbox (open)"]);
  expect(entries()).toEqual(["CloseCtrl+W"]);
  expect(focused()).toBe(entry("Close"));
  await user.keyboard("{Escape}");
  expect(menu()).toBeNull();
  expect(focused()).toBe(tab("sandbox"));
});

test("the neighbour is the entry that takes the place of the one that went away, or the last one", async () => {
  const [open, pin, copy, look, remove] = ["Open", "Pin", "Copy name", "Look inside", "Delete"].map((label) => ({ label, run: () => {} }));
  const close = vi.fn();
  const at = { x: 0, y: 0 }; // the same place, or the menu would be asked for anew
  const drawn = (...entries: (typeof open)[][]) => createElement(Menu, { label: "web-prod", at, entries, close });
  const { rerender } = render(drawn([open, pin], [copy, look], [remove]));
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  expect(focused()).toBe(entry("Open"));
  await user.keyboard("{ArrowDown}");
  rerender(drawn([open], [copy, look], [remove])); // the last one of its group
  expect(focused()).toBe(entry("Copy name"));
  await user.keyboard("{End}");
  rerender(drawn([open], [copy, look]));
  expect(focused()).toBe(entry("Look inside"));
  // Where the keyboard is, it stays, whatever else comes and goes.
  rerender(drawn([open, pin], [copy, look], [remove]));
  expect(focused()).toBe(entry("Look inside"));
  await user.keyboard("{Home}");
  rerender(drawn([open], [look]));
  expect(focused()).toBe(entry("Open"));
  // Nor does the menu take the keyboard back from where it has gone, which closes it.
  const elsewhere = document.body.appendChild(document.createElement("button"));
  onTestFinished(() => elsewhere.remove());
  elsewhere.focus();
  expect(close).toHaveBeenCalledOnce();
  rerender(drawn([look]));
  expect(focused()).toBe(elsewhere);
});

// An entry is told by what it is called, and not by its place. Told by its place, the one that has the keyboard
// would turn into its neighbour when something before it goes away, and Enter would do what nobody has chosen.
test("the keyboard stays on its entry when others come or go before it, and Enter does what that entry says", async () => {
  const ran: string[] = [];
  const [value, name, portal, edit, remove] = ["Copy value", "Copy name", "Open in the Azure portal", "Edit", "Delete secret"].map((label) => ({ label, run: () => void ran.push(label) }));
  const at = { x: 0, y: 0 }; // the same place, or the menu would be asked for anew
  const drawn = (...entries: (typeof value)[][]) => createElement(Menu, { label: "db-password", at, entries, close: () => {} });
  const lines = () => screen.getAllByRole("separator").length;
  const { rerender } = render(drawn([value], [portal], [remove]));
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  // A group before it goes away, as the one about the value does when the item is no secret of the user's any more.
  await user.keyboard("o");
  const there = focused();
  expect(there).toBe(entry("Open in the Azure portal"));
  rerender(drawn([], [portal], [remove]));
  expect(focused()).toBe(there);
  expect(there).toBe(entry("Open in the Azure portal"));
  expect(lines()).toBe(1);
  // It comes back, and more with it.
  rerender(drawn([value, name], [edit, portal], [remove]));
  expect(focused()).toBe(there);
  expect(there).toBe(entry("Open in the Azure portal"));
  expect(entries()).toEqual(["Copy value", "Copy name", "Edit", "Open in the Azure portal", "Delete secret"]);
  expect(lines()).toBe(2);
  // An entry of its own group goes away before it.
  rerender(drawn([value, name], [portal], [remove]));
  expect(focused()).toBe(there);
  expect(there).toBe(entry("Open in the Azure portal"));
  await user.keyboard("{Enter}");
  expect(ran).toEqual(["Open in the Azure portal"]);
  // When it goes away itself after that, the one that takes its place gets the keyboard. Its place is where it
  // is by then, and not where it was when the keyboard came to it.
  rerender(drawn([value, name], [portal], [edit], [remove]));
  expect(focused()).toBe(entry("Open in the Azure portal"));
  rerender(drawn([value, name], [edit], [remove]));
  expect(focused()).toBe(entry("Edit"));
  // One that is called something else now is another entry. The keyboard is at its place.
  await user.keyboard("{End}");
  rerender(drawn([value, name], [edit], [{ ...remove, label: "Asking Azure…" }]));
  expect(focused()).toBe(entry("Asking Azure…"));
  expect(ran).toEqual(["Open in the Azure portal"]);
});

test("a menu opens at the pointer, or at what has the keyboard, and stays inside the window", async () => {
  const user = await three();
  const measured = measure();
  await rightClick(user, tab("web-prod"), { clientX: 120, clientY: 30 });
  expect(place()).toEqual(["120px", "30px"]);
  await rightClick(user, tab("web-prod"), { clientX: innerWidth - 10, clientY: innerHeight - 10 });
  expect(place()).toEqual([`${innerWidth - 210}px`, `${innerHeight - 110}px`]);
  await rightClick(user, tab("web-prod"), { clientX: 1, clientY: 2 });
  expect(place()).toEqual(["4px", "4px"]);
  // A menu that is open goes to where the next one is asked for, as when the button did not go down first.
  fireEvent.contextMenu(tab("web-prod"), { clientX: 50, clientY: 60 });
  expect(place()).toEqual(["50px", "60px"]);
  await user.keyboard("{Escape}");
  tab("sandbox").focus();
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(place()).toEqual(["300px", "108px"]); // below the tab
  // And so for a vault in the list.
  await rightClick(user, vault("web-prod"), { clientX: 40, clientY: 200 });
  expect(place()).toEqual(["40px", "200px"]);
  await user.keyboard("{Escape}");
  for (const from of [vault("web-prod"), screen.getByRole("button", { name: "Pin web-prod" })]) {
    from.focus();
    await user.keyboard("{Shift>}{F10}{/Shift}");
    expect(place()).toEqual(["16px", "90px"]); // below the vault, whichever of its buttons has the keyboard
    await user.keyboard("{Escape}");
  }
  // And for an item of a vault.
  await user.click(tab("payments-prod"));
  await rightClick(user, await row("api-token"), { clientX: 400, clientY: 300 });
  expect(place()).toEqual(["400px", "300px"]);
  await user.keyboard("{Escape}");
  expect(focused()).toBe(grid());
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(place()).toEqual(["240px", "180px"]); // below its row
  measured.mockRestore();
});

// As a menu of the system does. Pushed back into the window, it would lie under the
// pointer, with an entry there that nobody has aimed at.
test("a menu without room below the pointer opens above it, and one without room on the right opens on the left", async () => {
  const user = await three();
  const measured = measure(); // a menu is 200 by 100 then
  const size = { width: innerWidth, height: innerHeight };
  onTestFinished(() => {
    measured.mockRestore();
    Object.assign(window, { innerWidth: size.width, innerHeight: size.height });
  });
  const at = async (clientX: number, clientY: number) => {
    await rightClick(user, tab("web-prod"), { clientX, clientY });
    return place().map(parseFloat);
  };
  expect(await at(500, innerHeight - 10)).toEqual([500, innerHeight - 110]); // its lower edge is at the pointer
  expect(await at(innerWidth - 10, 300)).toEqual([innerWidth - 210, 300]); // and here its right one
  // With just enough room it opens as ever, and with one pixel less on the other side.
  expect(await at(innerWidth - 204, innerHeight - 104)).toEqual([innerWidth - 204, innerHeight - 104]);
  expect(await at(innerWidth - 203, innerHeight - 103)).toEqual([innerWidth - 403, innerHeight - 203]);
  // A window that has room on neither side has all of the menu inside it, as near to the pointer as that leaves it.
  Object.assign(window, { innerWidth: 300, innerHeight: 150 });
  expect(await at(150, 80)).toEqual([96, 46]);
  expect(await at(150, 20)).toEqual([96, 20]); // each direction by itself
  expect(await at(250, 120)).toEqual([50, 20]);
  expect(await at(2, 120)).toEqual([4, 20]);
  // What the keyboard asks for is about no place of the pointer. It stays below what it is about, as far as that goes.
  await user.keyboard("{Escape}");
  tab("sandbox").focus();
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(place().map(parseFloat)).toEqual([96, 46]); // the tab ends at 300 and 108
});

// The list only draws the rows around those that can be seen. The selected one can be far from there.
test("the menu of an item that has scrolled out of sight opens below the list", async () => {
  contents["payments-prod"] = Array.from({ length: 100 }, (_, i) => item(Kind.Secret, `secret-${String(i).padStart(3, "0")}`));
  const user = await open("payments-prod", "secret-001");
  const measured = measure();
  grid().scrollTop = 60 * 32;
  fireEvent.scroll(grid());
  expect(screen.queryByRole("row", { name: /^secret-001/ })).toBeNull();
  grid().focus();
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(screen.getByRole("menu", { name: "secret-001" })).toBeTruthy();
  expect(place()).toEqual(["240px", "600px"]);
  measured.mockRestore();
});

// The system has uses of its own for Shift+F10 and for the menu key.
test("the keys that open a menu are not left to the system as well", async () => {
  const user = await open("payments-prod", "db-password");
  for (const from of [tab("payments-prod"), vault("web-prod"), grid()]) {
    for (const key of [{ key: "F10", shiftKey: true }, { key: "ContextMenu" }]) {
      expect(fireEvent.keyDown(from, key)).toBe(false);
      expect(menu()).toBeTruthy();
      await user.keyboard("{Escape}");
      expect(menu()).toBeNull();
    }
    expect(fireEvent.keyDown(from, { key: "F10" })).toBe(true); // which alone is no key for a menu
  }
});

test("a right click in a menu does nothing, and the system shows no menu of its own there", async () => {
  const user = await three();
  await rightClick(user, tab("web-prod"));
  expect(fireEvent.contextMenu(entry("Close the others"))).toBe(false);
  expect(fireEvent.contextMenu(screen.getByRole("menu"))).toBe(false);
  expect(screen.getByRole("menu", { name: "web-prod" })).toBeTruthy();
  expect(tabs()).toEqual(["payments-prod", "web-prod", "sandbox (open)"]);
});

// That click is the end of the press that has asked for the menu. It is not for what is under the pointer.
test("Ctrl and a click on a Mac open the menu and press nothing", async () => {
  const user = await open("payments-prod");
  ctrlClick(within(vault("web-prod")).getByText("web-prod"));
  expect(screen.getByRole("menu", { name: "web-prod" })).toBeTruthy();
  expect(focused()).toBe(entry("Open"));
  expect(tabs()).toEqual(["payments-prod (open)"]);
  // The next click is one as ever, also with the key still down.
  fireEvent.click(entry("Open"), { ctrlKey: true });
  expect(menu()).toBeNull();
  expect(tabs()).toEqual(["payments-prod", "web-prod (open)"]);
  ctrlClick(tab("payments-prod"));
  expect(screen.getByRole("menu", { name: "payments-prod" })).toBeTruthy();
  expect(tabs()).toEqual(["payments-prod", "web-prod (open)"]);
  await user.click(entry("Close"));
  expect(tabs()).toEqual(["web-prod (open)"]);
});

// Elsewhere the key changes nothing about a click, and no menu is asked for.
test("Ctrl and a click on Windows and Linux are a click", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("web-prod"));
  expect(menu()).toBeTruthy();
  await user.keyboard("{Control>}");
  await user.click(vault("sandbox"));
  await user.keyboard("{/Control}");
  expect(menu()).toBeNull();
  expect(tabs()).toEqual(["sandbox (open)"]);
  // Nor is it anything else when a key does the clicking, in a menu that the keyboard has asked for.
  vault("web-prod").focus();
  await user.keyboard("{Shift>}{F10}{/Shift}{Control>}");
  fireEvent.click(entry("Open"), { ctrlKey: true }); // as Enter does on a button
  await user.keyboard("{/Control}");
  expect(tabs()).toEqual(["sandbox", "web-prod (open)"]);
});

test("a right click on a vault offers what the buttons do, and does not open the vault", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("payments-prod"));
  expect(screen.getByRole("menu", { name: "payments-prod" })).toBeTruthy();
  expect(entries()).toEqual(["Open", "Pin", "Copy name", "Copy address", "Compare with another vault…", "Open in the Azure portal", "Open a terminal", "Look inside all vaults"]);
  expect(within(menu()!).getAllByRole("separator")).toHaveLength(3);
  expect(tabs()).toEqual([]);
  expect(go.Items).not.toHaveBeenCalled();
  expect(fireEvent.contextMenu(vault("payments-prod"))).toBe(false); // the system does not show its own as well
  // The menu's way to open it is the button's.
  await user.click(entry("Open"));
  expect(menu()).toBeNull();
  expect(tabs()).toEqual(["payments-prod (open)"]);
  await waitFor(() => expect(focused()).toBe(screen.getByRole("searchbox", { name: "Find in payments-prod" })));
});

test("opening a vault from its menu ends the search for it, as its button does", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  const search = screen.getByRole("searchbox", { name: "Find a vault" });
  await user.type(search, "web");
  await waitFor(() => expect(screen.queryByRole("button", { name: "sandbox" })).toBeNull());
  await rightClick(user, vault("web-prod"));
  await user.click(entry("Open"));
  expect(tabs()).toEqual(["web-prod (open)"]);
  expect(search).toHaveProperty("value", "");
  expect(vault("sandbox")).toBeTruthy();
});

test("a vault is pinned from its menu as with its button", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["Web-Prod"] });
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("payments-prod"));
  await user.click(entry("Pin"));
  expect(go.SetPinned).toHaveBeenLastCalledWith("payments-prod", true);
  await user.click(screen.getByRole("button", { name: "Pin payments-prod" }));
  expect(go.SetPinned.mock.calls).toEqual([["payments-prod", true], ["payments-prod", true]]);
  // Whether it is pinned does not depend on how its name is written.
  await rightClick(user, screen.getAllByRole("button", { name: "web-prod" })[0]);
  expect(entries().slice(0, 2)).toEqual(["Open", "Unpin"]);
  await user.click(entry("Unpin"));
  expect(go.SetPinned).toHaveBeenLastCalledWith("web-prod", false);
  // What goes wrong shows as it does for the button.
  go.SetPinned.mockRejectedValue(trouble(Reason.Other, { message: "the settings cannot be saved" }));
  await rightClick(user, vault("sandbox"));
  await user.click(entry("Pin"));
  expect(await screen.findByText(/the settings cannot be saved/i)).toBeTruthy();
});

// The window never writes to the clipboard. Go does, with names that it has checked.
test("the name and the address of a vault are copied by Go, and the note leaves by itself", async () => {
  go.CopyName.mockResolvedValue({} as never); // Go has no answer to these calls
  go.CopyAddress.mockResolvedValue({} as never);
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("payments-prod"));
  await user.click(entry("Copy name"));
  expect(go.CopyName).toHaveBeenCalledExactlyOnceWith("payments-prod", Kind.$zero, "");
  await waitFor(() => expect(status()).toBe("The name of payments-prod is on the clipboard."));
  // It is no secret, so nothing is to be cleared.
  expect(screen.queryByRole("button", { name: "Clear now" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Dismiss" })).toBeNull();
  await later(3000);
  expect(status()).toBe("The name of payments-prod is on the clipboard.");
  await later(2000);
  expect(status()).toBe("");
  await rightClick(user, vault("payments-prod"));
  await user.click(entry("Copy address"));
  expect(go.CopyAddress).toHaveBeenCalledExactlyOnceWith("payments-prod", Kind.$zero, "", "", false);
  await waitFor(() => expect(status()).toBe("The address of payments-prod is on the clipboard."));
  await later(5000);
  expect(status()).toBe("");
  expect(go.Copy).not.toHaveBeenCalled();
});

test("a name that cannot be copied says why", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  go.CopyName.mockRejectedValue(trouble(Reason.Other, { message: "there is no clipboard" }));
  await rightClick(user, vault("payments-prod"));
  await user.click(entry("Copy name"));
  expect(await within(screen.getByRole("complementary", { name: "Clipboard" })).findByText(/there is no clipboard/i)).toBeTruthy();
});

test("the menu of a vault leads to the portal as the button of an open vault does", async () => {
  const user = await open("payments-prod");
  await rightClick(user, vault("web-prod"));
  await user.click(entry("Open in the Azure portal"));
  expect(go.OpenPortal).toHaveBeenLastCalledWith("web-prod", Kind.$zero, "");
  await user.click(screen.getByRole("button", { name: "Open in the Azure portal" }));
  expect(go.OpenPortal).toHaveBeenLastCalledWith("payments-prod", Kind.$zero, "");
  go.OpenPortal.mockRejectedValue(trouble(Reason.Other, { message: "there is no browser" }));
  await rightClick(user, vault("web-prod"));
  await user.click(entry("Open in the Azure portal"));
  expect(await screen.findByText(/there is no browser/i)).toBeTruthy();
  expect(tabs()).toEqual(["payments-prod (open)"]);
});

// Go only finds the place in the portal of a vault that Azure lists, so only those have the button.
test("a vault that Azure does not list has no entry for the portal", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("build-agents"));
  expect(entries()).toEqual(["Open", "Unpin", "Copy name", "Copy address", "Compare with another vault…", "Open a terminal", "Look inside all vaults"]);
});

// A pin is kept for all tenants, and the page can pin any name. Go copies the name and
// the address of a vault that Azure lists here, or that the user has opened.
test("the name and the address of a pinned vault that Azure does not list are copied once it is open", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["Build-Agents"] });
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("Build-Agents"));
  for (const copy of [entry("Copy name"), entry("Copy address")]) {
    expect(copy.getAttribute("aria-disabled")).toBe("true");
    expect(copy.title).toBe("Azure has not listed this vault for you in this tenant. Open it first.");
    await user.click(copy);
  }
  expect(menu()).toBeTruthy();
  for (const listed of [entry("Open"), entry("Unpin")]) expect([listed.getAttribute("aria-disabled"), listed.title]).toEqual([null, ""]);
  await user.click(entry("Open")); // Go asks the user about this one
  expect(go.AllowVault).toHaveBeenCalledExactlyOnceWith("build-agents");
  await waitFor(() => expect(tabs()).toEqual(["build-agents (open)"]));
  for (const name of ["Copy name", "Copy address"]) {
    await rightClick(user, vault("Build-Agents"));
    expect([entry(name).getAttribute("aria-disabled"), entry(name).title]).toEqual([null, ""]);
    await user.click(entry(name));
    expect(menu()).toBeNull();
  }
  expect(go.CopyName.mock.calls).toEqual([["Build-Agents", Kind.$zero, ""]]);
  expect(go.CopyAddress.mock.calls).toEqual([["Build-Agents", Kind.$zero, "", "", false]]);
});

test("the menu of a vault compares it with another one, as the button of an open vault does, and does not open it", async () => {
  const user = await open("payments-prod");
  await rightClick(user, vault("web-prod"));
  await user.click(entry("Compare with another vault…"));
  expect(menu()).toBeNull();
  const box = () => within(screen.getByRole("dialog", { name: "Compare web-prod with another vault" }));
  const other = box().getByRole<HTMLSelectElement>("combobox", { name: "With" });
  expect([...other.options].map((o) => o.text)).toEqual(["Choose a vault", "payments-prod", "sandbox"]);
  expect(tabs()).toEqual(["payments-prod (open)"]);
  expect(go.Items).not.toHaveBeenCalledWith("web-prod", expect.anything(), expect.anything());
  await user.selectOptions(other, "payments-prod");
  await user.click(box().getByRole("button", { name: "Compare" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("No secrets are in both vaults, 1 only in web-prod and 3 only in payments-prod."));
  expect(go.Compare).toHaveBeenCalledExactlyOnceWith("web-prod", "payments-prod");
  // What it copies from there shows in the open vault that it goes to, as after a comparison that this one has begun.
  await user.click(box().getByRole("button", { name: "Copy 1 to payments-prod…" }));
  await user.click(within(screen.getByRole("dialog", { name: "Copy 1 secret from web-prod" })).getByRole("button", { name: "Copy" }));
  await waitFor(() => expect(go.CopySecrets).toHaveBeenCalledExactlyOnceWith("web-prod", ["cookie-key"], "payments-prod", ""));
  await user.click(await within(screen.getByRole("dialog", { name: "Copy 1 secret from web-prod" })).findByRole("button", { name: "Done" }));
  await user.click(box().getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(await row("cookie-key")).toBeTruthy();
  expect(tabs()).toEqual(["payments-prod (open)"]);
  // It is the dialog that the button of the vault opens, once that is open.
  await user.click(vault("web-prod"));
  await user.click(await screen.findByRole("button", { name: "Compare secrets with another vault" }));
  expect(screen.getByRole("dialog", { name: "Compare web-prod with another vault" })).toBeTruthy();
});

// Go compares vaults that the window may reach: those that Azure lists here, and those that the user has opened.
test("a pinned vault that Azure does not list is compared once it is open", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["Build-Agents"] });
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("Build-Agents"));
  const compare = entry("Compare with another vault…");
  expect(compare.getAttribute("aria-disabled")).toBe("true");
  expect(compare.title).toBe("Azure has not listed this vault for you in this tenant. Open it first.");
  await user.click(compare);
  expect(menu()).toBeTruthy();
  expect(screen.queryByRole("dialog")).toBeNull();
  await user.click(entry("Open"));
  await waitFor(() => expect(tabs()).toEqual(["build-agents (open)"]));
  await rightClick(user, vault("Build-Agents"));
  expect([entry("Compare with another vault…").getAttribute("aria-disabled"), entry("Compare with another vault…").title]).toEqual([null, ""]);
  await user.click(entry("Compare with another vault…"));
  // A vault is written in one way here, whatever its pin calls it.
  expect(screen.getByRole("dialog", { name: "Compare build-agents with another vault" })).toBeTruthy();
});

// It is a dialog of a vault like the one that the vault's own button opens, with values that somebody may have agreed to have read.
test("a comparison that the menu of a vault has begun stays in sight when another vault opens meanwhile", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)));
  const user = await open("payments-prod");
  await user.click(vault("build-agents"));
  await rightClick(user, vault("web-prod"));
  await user.click(entry("Compare with another vault…"));
  const dialog = screen.getByRole("dialog", { name: "Compare web-prod with another vault" });
  const other = within(dialog).getByRole("combobox", { name: "With" });
  other.focus();
  await act(async () => allow(true));
  expect(tabs()).toEqual(["payments-prod (open)", "build-agents, not looked at yet"]);
  expect(screen.getByRole("dialog", { name: "Compare web-prod with another vault" })).toBe(dialog);
  expect(focused()).toBe(other);
  expect(within(dialog).getByText("build-agents is open in its tab.")).toBeTruthy();
});

test("without a list of vaults there is nothing to look inside", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["build-agents"] });
  go.Vaults.mockResolvedValue([]);
  const user = start();
  await begun(); // a menu closes when something else gets the keyboard
  await rightClick(user, await screen.findByRole("button", { name: "build-agents" }));
  expect(entries()).toEqual(["Open", "Unpin", "Copy name", "Copy address", "Compare with another vault…", "Open a terminal"]);
});

test("the menu of a vault looks inside all vaults for what was typed, as the button does", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  const search = screen.getByRole("searchbox", { name: "Find a vault" });
  await user.type(search, "prod");
  await waitFor(() => expect(screen.queryByRole("button", { name: "sandbox" })).toBeNull());
  await rightClick(user, vault("web-prod"));
  expect(entries().at(-1)).toBe(screen.getByRole("button", { name: /^Look inside/ }).textContent);
  await user.click(entry("Look inside all vaults for prod"));
  expect(screen.getByRole("dialog", { name: "Look inside all vaults" })).toBeTruthy();
  expect(screen.getByRole<HTMLInputElement>("searchbox", { name: "Find in all vaults" }).value).toBe("prod");
  expect(search).toHaveProperty("value", "");
  expect(tabs()).toEqual([]);
});

test("the keyboard opens the menu of the vault that it is on", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  for (const from of [vault("web-prod"), screen.getByRole("button", { name: "Pin web-prod" })]) {
    from.focus();
    await user.keyboard("{Shift>}{F10}{/Shift}");
    expect(screen.getByRole("menu", { name: "web-prod" })).toBeTruthy();
    expect(focused()).toBe(entry("Open"));
    await user.keyboard("{Escape}");
    expect(menu()).toBeNull();
    expect(focused()).toBe(from);
  }
  expect(tabs()).toEqual([]);
  vault("sandbox").focus();
  await user.keyboard("{ContextMenu}{Enter}");
  expect(tabs()).toEqual(["sandbox (open)"]);
});

test("a right click on a secret selects it, and offers what its details do", async () => {
  const versions = slowly();
  const user = await open("payments-prod");
  const secret = await row("db-password");
  await rightClick(user, secret);
  expect(secret.getAttribute("aria-selected")).toBe("true");
  expect(details("db-password")).toBeTruthy();
  expect(screen.getByRole("menu", { name: "db-password" })).toBeTruthy();
  expect(entries()).toEqual(["Copy valueCtrl+Shift+C", "Show value", "Copy name", "Copy address", "New version", "Edit", "Copy to a vault…", "Open in the Azure portal", "Delete secret"]);
  expect(within(menu()!).getAllByRole("separator")).toHaveLength(4);
  expect(entry("Delete secret").className).toBe("danger");
  expect(fireEvent.contextMenu(secret)).toBe(false); // the system does not show its own as well
  expect(focused()).toBe(entry("Copy value"));
  // Azure wants to know which version to edit. Until it is known the button does nothing, and neither does the entry.
  for (const edit of [entry("Edit"), screen.getByRole("button", { name: "Edit" })]) expect(edit.getAttribute("aria-disabled")).toBe("true");
  await user.click(entry("Edit"));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(menu()).toBeTruthy();
  await versions();
  await waitFor(() => expect(entry("Edit").getAttribute("aria-disabled")).toBe("false"));
  expect(focused()).toBe(entry("Edit")); // the menu is the same one
  await user.click(entry("Edit"));
  expect(menu()).toBeNull();
  expect(screen.getByRole("dialog", { name: "Edit db-password" })).toBeTruthy();
});

// The value starts afresh when another version has become the current one. A menu that
// did so as well would have the keyboard on its first entry, and Enter would copy the secret.
test("a menu that is open stays the same one when the versions know of a newer one", async () => {
  const real = go.Versions.getMockImplementation()!;
  let arrive!: () => void;
  go.Versions.mockImplementationOnce(async (...args) => {
    await new Promise<void>((resolve) => (arrive = resolve));
    const [current, before] = (await real(...args))!;
    return [{ ...current, created: days(-1), updated: days(-1) }, before];
  });
  const user = await open("payments-prod");
  await rightClick(user, await row("db-password"));
  await waitFor(() => expect(go.Versions).toHaveBeenCalled());
  await user.keyboard("{End}");
  const last = entry("Delete secret");
  expect(focused()).toBe(last);
  await act(async () => arrive());
  await screen.findByRole("group", { name: "Versions" });
  expect(entries()).toEqual(["Copy valueCtrl+Shift+C", "Show value", "Copy name", "Copy address", "New version", "Edit", "Copy to a vault…", "Open in the Azure portal", "Delete secret"]);
  expect(focused()).toBe(last);
  // What is about the value is about the one that shows now.
  await user.click(entry("Show value"));
  expect(await screen.findByText("value of db-password")).toBeTruthy();
  await rightClick(user, await row("db-password"));
  expect(entries().slice(0, 2)).toEqual(["Copy valueCtrl+Shift+C", "Hide value"]);
});

test("the entries of a secret's menu do what the buttons of its details do", async () => {
  const user = await open("payments-prod", "db-password");
  await screen.findByRole("group", { name: "Versions" });
  const secret = await row("db-password");
  const choose = async (name: string) => {
    await rightClick(user, secret);
    await user.click(entry(name));
    expect(menu(), name).toBeNull();
  };
  const press = (name: string) => user.click(within(details("db-password")!).getByRole("button", { name }));
  const twice = (...call: unknown[]) => [call, call];

  await choose("Copy value");
  await press("Copy value");
  expect(go.Copy.mock.calls).toEqual(twice("payments-prod", "db-password", "", ""));
  await choose("Copy address");
  await press("Copy address");
  expect(go.CopyAddress.mock.calls).toEqual(twice("payments-prod", Kind.Secret, "db-password", "", false));
  await choose("Open in the Azure portal");
  await press("Open in the Azure portal");
  expect(go.OpenPortal.mock.calls).toEqual(twice("payments-prod", Kind.Secret, "db-password"));
  for (const [name, title] of [
    ["New version", "New version of db-password"],
    ["Edit", "Edit db-password"],
    ["Copy to a vault…", "Copy db-password"],
  ]) {
    for (const way of [choose, press]) {
      await way(name);
      expect(screen.getByRole("dialog", { name: title }), name).toBeTruthy();
      await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(screen.queryByRole("dialog"), name).toBeNull());
    }
  }
  // The details have no button for the name. Go copies it, as it copies the address.
  go.CopyName.mockResolvedValue({} as never); // Go has no answer to this call
  await choose("Copy name");
  expect(go.CopyName).toHaveBeenCalledExactlyOnceWith("payments-prod", Kind.Secret, "db-password");
  await waitFor(() => expect(status()).toBe("The name of db-password is on the clipboard."));
  expect(screen.queryByRole("button", { name: "Clear now" })).toBeNull();
  await later(5000);
  expect(status()).toBe("");
  expect(go.Reveal).not.toHaveBeenCalled();
});

test("the menu shows the value of a secret and hides it, and there is no menu on the value", async () => {
  const user = await open("payments-prod");
  const secret = await row("db-password");
  await rightClick(user, secret);
  await user.click(entry("Show value"));
  const value = await screen.findByText("value of db-password");
  expect(go.Reveal).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", "");
  expect(screen.getByRole("button", { name: "Hide value" })).toBeTruthy();
  // Neither ours nor the system's, which would offer to look the value up on the web.
  expect(fireEvent.contextMenu(value)).toBe(false);
  await rightClick(user, value);
  expect(menu()).toBeNull();
  await rightClick(user, secret);
  expect(entries().slice(0, 2)).toEqual(["Copy valueCtrl+Shift+C", "Hide value"]);
  await user.click(entry("Hide value"));
  expect(screen.queryByText("value of db-password")).toBeNull();
  expect(screen.getByRole("button", { name: "Show value" })).toBeTruthy();
  expect(go.Reveal).toHaveBeenCalledTimes(1);
});

test("what is not a secret that people look after has less in its menu", async () => {
  contents["payments-prod"].push(item(Kind.Secret, "left-behind", { managed: true }));
  const user = await open("payments-prod");
  const less = ["Copy name", "Copy address", "Open in the Azure portal"];
  for (const [name, offered] of [
    ["signing", ["Copy name", "Copy address", "New version", "Open in the Azure portal", "Delete key"]],
    ["pay", [...less, "Delete certificate"]],
    ["left-behind", ["Copy valueCtrl+Shift+C", "Show value", ...less]], // Azure looks after this one, for a certificate
  ] as const) {
    await rightClick(user, await row(name));
    expect(screen.getByRole("menu", { name })).toBeTruthy();
    expect(entries(), name).toEqual(offered);
  }
  await rightClick(user, await row("signing"));
  await user.click(entry("Copy name"));
  expect(go.CopyName).toHaveBeenLastCalledWith("payments-prod", Kind.Key, "signing");
  await rightClick(user, await row("pay"));
  await user.click(entry("Copy address"));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Certificate, "pay", "", false);
  await rightClick(user, await row("pay"));
  await user.click(entry("Open in the Azure portal"));
  expect(go.OpenPortal).toHaveBeenLastCalledWith("payments-prod", Kind.Certificate, "pay");
  await rightClick(user, await row("left-behind"));
  await user.click(entry("Copy value"));
  expect(go.Copy).toHaveBeenLastCalledWith("payments-prod", "left-behind", "", "");
});

test.each(["{Shift>}{F10}{/Shift}", "{ContextMenu}"])("%s opens the menu of the item that is selected", async (key) => {
  const user = await open("payments-prod");
  grid().focus();
  await user.keyboard(key); // nothing is selected, so there is nothing to offer
  expect(menu()).toBeNull();
  await user.keyboard("{ArrowDown}{ArrowDown}");
  expect(details("db-password")).toBeTruthy();
  await user.keyboard(key);
  expect(screen.getByRole("menu", { name: "db-password" })).toBeTruthy();
  expect(focused()).toBe(entry("Copy value"));
  // The arrows are for the menu now, and so is Escape, which leaves the details open.
  for (const [pressed, there] of [
    ["{End}", "Delete secret"],
    ["{ArrowDown}", "Copy value"], // around
    ["{ArrowUp}", "Delete secret"],
    ["{ArrowUp}", "Open in the Azure portal"],
    ["{Home}", "Copy value"],
    ["{ArrowDown}", "Show value"],
  ]) {
    await user.keyboard(pressed);
    expect(focused(), pressed).toBe(entry(there));
  }
  expect((await row("db-password")).getAttribute("aria-selected")).toBe("true");
  await user.keyboard("{Escape}");
  expect(menu()).toBeNull();
  expect(details("db-password")).toBeTruthy();
  expect(focused()).toBe(grid());
  await user.keyboard("{Escape}");
  expect(details("db-password")).toBeNull();
});

// The keys beside an entry are not a part of its name, so a screen reader hears of them in the way made for that.
test("a screen reader hears the shortcuts that a menu shows", async () => {
  const user = await open("payments-prod");
  await rightClick(user, await row("db-password"));
  expect(entries().slice(0, 2)).toEqual(["Copy valueCtrl+Shift+C", "Show value"]);
  expect(entry("Copy value").getAttribute("aria-keyshortcuts")).toBe("Control+Shift+C");
  expect(within(entry("Copy value")).getByText("Ctrl+Shift+C").getAttribute("aria-hidden")).toBe("true");
  expect(entry("Show value").hasAttribute("aria-keyshortcuts")).toBe(false);
  await user.click(vault("web-prod"));
  // Only the tab that shows closes with a key.
  await rightClick(user, tab("web-prod"));
  expect(entry("Close").getAttribute("aria-keyshortcuts")).toBe("Control+W");
  await rightClick(user, tab("payments-prod"));
  expect(entries()).toEqual(["Close", "Close the others"]);
  expect(entry("Close").hasAttribute("aria-keyshortcuts")).toBe(false);
});

test("a Mac's shortcuts are shown and spoken with its own keys", async () => {
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)" });
  vi.resetModules();
  const { shortcut, spoken } = await import("./hooks");
  vi.unstubAllGlobals();
  expect([shortcut("mod", "shift", "C"), spoken("mod", "shift", "C")]).toEqual(["⌘⇧C", "Meta+Shift+C"]);
  expect([shortcut("mod", "W"), spoken("mod", "W")]).toEqual(["⌘W", "Meta+W"]);
});

// As in a menu of the system. The keys beside an entry are those that do the same when no menu is open.
test("the shortcuts that a menu shows are for when it is closed", async () => {
  const user = await open("payments-prod");
  await rightClick(user, await row("db-password"));
  expect(entries()[0]).toBe("Copy valueCtrl+Shift+C");
  await user.keyboard("{Control>}{Shift>}C{/Shift}{/Control}");
  expect(go.Copy).not.toHaveBeenCalled();
  expect(focused()).toBe(entry("Copy value"));
  await user.keyboard("{Escape}{Control>}{Shift>}C{/Shift}{/Control}");
  expect(go.Copy).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", "", "");
  await rightClick(user, tab("payments-prod"));
  expect(entries()).toEqual(["CloseCtrl+W"]);
  await user.keyboard("{Control>}w{/Control}");
  expect(tabs()).toEqual(["payments-prod (open)"]);
  expect(focused()).toBe(entry("Close"));
  await user.keyboard("{Escape}{Control>}w{/Control}");
  expect(tabs()).toEqual([]);
});

test("the menu of an item is about the version that its details show", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(within(await screen.findByRole("group", { name: "Versions" })).getAllByRole("button")[1]);
  const secret = await row("db-password");
  await rightClick(user, secret); // it is selected already, and is not selected anew, so its details stay as they are
  await user.click(entry("Copy address"));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password", older, false);
  await rightClick(user, secret);
  await user.click(entry("Copy value"));
  expect(go.Copy).toHaveBeenLastCalledWith("payments-prod", "db-password", older, "");
  await waitFor(() => expect(status()).toMatch(/older version/));
});

test("a secret is deleted from its menu as with its button, and once is enough", async () => {
  const user = await open("payments-prod");
  const secret = await row("db-password");
  let answer!: (yes: boolean) => void;
  go.DeleteSecret.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await rightClick(user, secret);
  await user.click(entry("Delete secret"));
  expect(go.DeleteSecret).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password");
  // Go asks the user. Until they have answered, the entry is as the button is.
  await rightClick(user, secret);
  expect(entry("Asking Azure…").textContent).toBe(screen.getByRole("button", { name: "Asking Azure…" }).textContent);
  expect(entry("Asking Azure…").getAttribute("aria-disabled")).toBe("true");
  await user.click(entry("Asking Azure…"));
  expect(menu()).toBeTruthy();
  expect(go.DeleteSecret).toHaveBeenCalledTimes(1);
  await act(async () => answer(false)); // they have changed their mind
  expect(entry("Delete secret").getAttribute("aria-disabled")).not.toBe("true");
  await user.click(entry("Delete secret"));
  expect(go.DeleteSecret).toHaveBeenCalledTimes(2);
  await waitFor(() => expect(screen.queryByRole("row", { name: /^db-password/ })).toBeNull());
  expect(screen.getByText("db-password was deleted.", { exact: false })).toBeTruthy();
});

// Its details draw it, so what takes them away takes it along. That is for good.
test("the menu of an item that leaves the list does not come back with it", async () => {
  const user = await open("payments-prod");
  await rightClick(user, await row("db-password"));
  expect(menu()).toBeTruthy();
  const all = contents["payments-prod"];
  contents["payments-prod"] = all.filter((i) => i.name !== "db-password");
  fireEvent.keyDown(window, { key: "F5" });
  await waitFor(() => expect(screen.queryByRole("row", { name: /^db-password/ })).toBeNull());
  expect(menu()).toBeNull();
  contents["payments-prod"] = all;
  fireEvent.keyDown(window, { key: "F5" });
  await row("db-password");
  expect(details("db-password")).toBeTruthy(); // it is still the one selected
  expect(menu()).toBeNull();
  // Nor after another vault has come to the front without a click, as one does that opens late.
  await rightClick(user, await row("db-password"));
  expect(menu()).toBeTruthy();
  fireEvent.click(vault("web-prod"));
  expect(tabs()).toEqual(["payments-prod", "web-prod (open)"]);
  expect(menu()).toBeNull();
  fireEvent.click(tab("payments-prod"));
  expect(details("db-password")).toBeTruthy();
  expect(menu()).toBeNull();
});

// Enter in a menu that was about another item for a moment would do to that one what was meant for this one.
test("the menu of an item is never drawn for another one", async () => {
  const user = await open("payments-prod");
  const drawn: (string | null)[] = [];
  const watch = new MutationObserver((changes) => changes.forEach((c) => c.addedNodes.forEach((n) => n instanceof Element && n.matches("[role=menu]") && drawn.push(n.getAttribute("aria-label")))));
  watch.observe(document.body, { childList: true });
  await rightClick(user, await row("db-password"));
  fireEvent.click(await row("api-token")); // without the button going down first, so the menu does not close by itself
  await waitFor(() => expect(details("api-token")).toBeTruthy());
  expect(menu()).toBeNull();
  await later(50);
  watch.disconnect();
  expect(drawn).toEqual(["db-password"]);
});

// The current version in place of the one that was asked for could be copied unnoticed.
test("there is no menu while the version of an address is looked for, and none comes later", async () => {
  const versions = slowly();
  const user = start();
  await user.click(await screen.findByRole("searchbox", { name: "Find a vault" }));
  await user.paste(`https://payments-prod.vault.azure.net/secrets/db-password/${older}`);
  await user.keyboard("{Enter}");
  expect(await screen.findByText("Looking for the version in the address…")).toBeTruthy();
  grid().focus();
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(menu()).toBeNull();
  await versions();
  await screen.findByRole("button", { name: "Copy value" });
  expect(menu()).toBeNull();
  await user.keyboard("{Shift>}{F10}{/Shift}");
  await user.click(entry("Copy address"));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password", older, false);
});

// The row of that item is selected already. Selecting it once more would be turning to it
// anew, and its details would start again with the current version.
test("a right click on the item of an address is about the version in it, as the key for menus is", async () => {
  const user = start();
  await user.click(await screen.findByRole("searchbox", { name: "Find a vault" }));
  await user.paste(`https://payments-prod.vault.azure.net/secrets/db-password/${older}`);
  await user.keyboard("{Enter}");
  await screen.findByRole("button", { name: "Copy value" });
  await rightClick(user, await row("db-password"));
  await user.click(entry("Copy value"));
  expect(go.Copy).toHaveBeenLastCalledWith("payments-prod", "db-password", older, "");
  await waitFor(() => expect(status()).toMatch(/older version/));
  // Nor does the click that a Mac sends after it turn to the item anew.
  ctrlClick(await row("db-password"));
  await user.click(entry("Copy address"));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password", older, false);
});

// In a release Wails shows the system's menu nowhere but where the style sheet asks for it,
// which is in the fields to search in. The page takes it away from no field.
test("a right click in a text field is left to the system, and elsewhere it does nothing", async () => {
  const user = await open("payments-prod", "db-password");
  for (const field of [screen.getByRole("searchbox", { name: "Find a vault" }), screen.getByRole("searchbox", { name: "Find in payments-prod" })]) {
    await rightClick(user, tab("payments-prod"));
    expect(menu()).toBeTruthy();
    expect(fireEvent.contextMenu(field)).toBe(true);
    expect(menu()).toBeNull();
    await rightClick(user, field);
    expect(menu()).toBeNull();
  }
  for (const nothing of [screen.getByRole("heading", { name: "payments-prod" }), screen.getByRole("columnheader", { name: "Name" }), details("db-password")!, screen.getByRole("complementary", { name: "Clipboard" })]) {
    await rightClick(user, nothing);
    expect(menu()).toBeNull();
  }
  await user.click(screen.getByRole("button", { name: "New secret" }));
  const name = within(screen.getByRole("dialog", { name: "New secret in payments-prod" })).getByLabelText("Name");
  expect(fireEvent.contextMenu(name)).toBe(true);
  expect(menu()).toBeNull();
});
