import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { later, open } from "./test/setup";

/** rightClick presses the other button of the mouse, at a place in the window if one is given. */
const rightClick = (user: UserEvent, target: Element, coords?: { clientX: number; clientY: number }) => user.pointer({ keys: "[MouseRight]", target, coords });
const menu = () => screen.queryByRole("menu");
const entries = () => within(screen.getByRole("menu")).getAllByRole("menuitem").map((e) => e.textContent);
const entry = (name: string) => within(screen.getByRole("menu")).getByRole("menuitem", { name });
const tab = (name: string) => screen.getByRole("tab", { name });
const tabs = () => screen.queryAllByRole("tab").map((t) => `${t.textContent}${t.getAttribute("aria-selected") === "true" ? " (open)" : ""}`);
const focused = () => document.activeElement;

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
});

test("a menu opens at the pointer, or at what has the keyboard, and stays inside the window", async () => {
  const user = await three();
  const place = () => [menu()!.style.left, menu()!.style.top];
  // jsdom has no layout: every element is as large as this, and here.
  const measured = vi.spyOn(Element.prototype, "getBoundingClientRect").mockReturnValue({ left: 300, top: 8, right: 500, bottom: 108, width: 200, height: 100, x: 300, y: 8, toJSON: () => "" });
  await rightClick(user, tab("web-prod"), { clientX: 120, clientY: 30 });
  expect(place()).toEqual(["120px", "30px"]);
  await rightClick(user, tab("web-prod"), { clientX: innerWidth - 10, clientY: innerHeight - 10 });
  expect(place()).toEqual([`${innerWidth - 204}px`, `${innerHeight - 104}px`]);
  await user.keyboard("{Escape}");
  tab("sandbox").focus();
  await user.keyboard("{Shift>}{F10}{/Shift}");
  expect(place()).toEqual(["300px", "108px"]); // below the tab
  measured.mockRestore();
});

test("a right click in a menu does nothing, and the system shows no menu of its own there", async () => {
  const user = await three();
  await rightClick(user, tab("web-prod"));
  expect(fireEvent.contextMenu(entry("Close the others"))).toBe(false);
  expect(fireEvent.contextMenu(screen.getByRole("menu"))).toBe(false);
  expect(screen.getByRole("menu", { name: "web-prod" })).toBeTruthy();
  expect(tabs()).toEqual(["payments-prod", "web-prod", "sandbox (open)"]);
});
