import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { Reason } from "./api";
import { go, trouble } from "./test/go";
import { begun, later, open, start } from "./test/setup";

const vaults = () => screen.findByRole("separator", { name: "Width of the list of vaults" });
const details = () => screen.findByRole("separator", { name: "Width of the details" });
const values = (edge: HTMLElement) => ["aria-valuemin", "aria-valuenow", "aria-valuemax"].map((name) => Number(edge.getAttribute(name)));
// The width that the page has set, or nothing where the style sheet says how wide it is.
const sidebar = () => document.querySelector<HTMLElement>(".workspace")!.style.getPropertyValue("--sidebar");
const beside = () => screen.getByRole("tabpanel").querySelector<HTMLElement>(".contents")!.style.getPropertyValue("--details");

/** resize makes the window that wide, as the system does when somebody drags its edge. */
const resize = (width: number) =>
  act(() => {
    window.innerWidth = width;
    window.dispatchEvent(new Event("resize"));
  });
const press = (edge: HTMLElement, clientX: number) => fireEvent.pointerDown(edge, { clientX, pointerId: 7, button: 0 });
const move = (edge: HTMLElement, clientX: number) => fireEvent.pointerMove(edge, { clientX, pointerId: 7 });
const release = (edge: HTMLElement, clientX: number) => fireEvent.pointerUp(edge, { clientX, pointerId: 7 });

/** keeps has the settings remember the widths, as Go does. */
function keeps(paneWidths: Record<string, number> = {}) {
  const settings = go.Settings.getMockImplementation()!;
  go.Settings.mockImplementation(async () => ({ ...(await settings()), paneWidths: { ...paneWidths } }));
  go.SetPaneWidth.mockImplementation(async (pane, width) => {
    if (width) paneWidths[pane] = width;
    else delete paneWidths[pane];
  });
  return paneWidths;
}

beforeEach(() => {
  window.innerWidth = 1240; // as Strongroom opens
});
afterEach(() => {
  window.innerWidth = 1024;
});

test("the panes are as wide as the style sheet says until somebody drags an edge", async () => {
  await open("payments-prod", "db-password");
  const edge = await vaults();
  expect(values(edge)).toEqual([200, 256, 480]);
  expect(edge.getAttribute("aria-orientation")).toBe("vertical");
  expect(edge.tabIndex).toBe(0);
  expect(sidebar()).toBe("");
  // A third of what the vault has, as the style sheet says, and at most 60% of it.
  expect(values(await details())).toEqual([300, 335, 590]);
  expect((await details()).getAttribute("aria-orientation")).toBe("vertical");
  expect((await details()).tabIndex).toBe(0);
  expect(beside()).toBe("");
  // The details are never wider than 420 pixels by themselves, nor narrower than 300.
  await resize(2400);
  expect(values(await details())).toEqual([300, 420, 1286]);
  await resize(820);
  expect(values(await details())).toEqual([300, 300, 300]);
  expect([sidebar(), beside()]).toEqual(["", ""]);
  expect(go.SetPaneWidth).not.toHaveBeenCalled();
});

// A number alone could be anything, and a screen reader says it as a share of the way from the least to the most.
test("an edge says how wide its pane is, in pixels", async () => {
  keeps({ details: 400 });
  await open("payments-prod", "db-password");
  const edge = await vaults();
  expect(edge.getAttribute("aria-valuetext")).toBe("256 pixels");
  expect((await details()).getAttribute("aria-valuetext")).toBe("400 pixels");
  press(edge, 256);
  move(edge, 373);
  expect(edge.getAttribute("aria-valuetext")).toBe("373 pixels");
  release(edge, 373);
});

test("the widths that Go has kept are used from the start", async () => {
  keeps({ sidebar: 320, details: 400 });
  await open("payments-prod", "db-password");
  expect(values(await vaults())).toEqual([200, 320, 480]);
  expect(sidebar()).toBe("320px");
  expect(values(await details())).toEqual([300, 400, 552]); // of 920 that are left for the vault
  expect(beside()).toBe("400px");
  expect(go.SetPaneWidth).not.toHaveBeenCalled();
});

test("the edge of the list of vaults follows the pointer, and Go hears of it at the end", async () => {
  const kept = keeps();
  const held = vi.spyOn(Element.prototype, "setPointerCapture");
  start();
  const edge = await vaults();
  move(edge, 300); // the pointer only passes
  expect(sidebar()).toBe("");
  press(edge, 256);
  expect(held).toHaveBeenCalledExactlyOnceWith(7); // so that the pointer stays the edge's, wherever it is
  expect(held.mock.contexts[0]).toBe(edge);
  expect(edge.hasAttribute("data-dragged")).toBe(true);
  move(edge, 300);
  expect(sidebar()).toBe("300px");
  expect(values(edge)).toEqual([200, 300, 480]);
  move(edge, 340.4);
  expect(sidebar()).toBe("340px"); // whole pixels
  move(edge, 2000);
  expect(sidebar()).toBe("480px");
  move(edge, -50);
  expect(sidebar()).toBe("200px");
  move(edge, 310);
  expect(go.SetPaneWidth).not.toHaveBeenCalled();
  release(edge, 310);
  expect(go.SetPaneWidth).toHaveBeenCalledExactlyOnceWith("sidebar", 310);
  expect(edge.hasAttribute("data-dragged")).toBe(false);
  expect(sidebar()).toBe("310px");
  await waitFor(() => expect(go.Settings).toHaveBeenCalledTimes(2));
  move(edge, 400); // nobody holds it any more
  expect(sidebar()).toBe("310px");
  expect(kept).toEqual({ sidebar: 310 });
  held.mockRestore();
});

test("the edge of the details follows the pointer the other way", async () => {
  const kept = keeps();
  await open("payments-prod", "db-password");
  const edge = await details();
  press(edge, 905);
  move(edge, 805);
  expect(beside()).toBe("435px");
  expect(values(edge)).toEqual([300, 435, 590]);
  move(edge, 0);
  expect(beside()).toBe("590px"); // 60% of the vault
  move(edge, 2000);
  expect(beside()).toBe("300px");
  move(edge, 855);
  expect(go.SetPaneWidth).not.toHaveBeenCalled();
  release(edge, 855);
  expect(go.SetPaneWidth).toHaveBeenCalledExactlyOnceWith("details", 385);
  await waitFor(() => expect(go.Settings).toHaveBeenCalledTimes(2));
  expect(beside()).toBe("385px");
  expect(kept).toEqual({ details: 385 });
});

test("a press that does not move, or of another button, changes nothing", async () => {
  keeps({ sidebar: 300 });
  start();
  const edge = await vaults();
  press(edge, 300);
  release(edge, 300);
  press(edge, 300);
  move(edge, 340);
  move(edge, 300); // and back
  release(edge, 300);
  fireEvent.pointerDown(edge, { clientX: 300, pointerId: 7, button: 2 });
  move(edge, 400);
  release(edge, 400);
  expect(sidebar()).toBe("300px");
  expect(go.SetPaneWidth).not.toHaveBeenCalled();
});

// The system can take the pointer away, as for a gesture of its own.
test("a drag that the system ends is over, and kept as far as it came", async () => {
  keeps();
  start();
  const edge = await vaults();
  press(edge, 256);
  move(edge, 300);
  fireEvent.pointerCancel(edge, { pointerId: 7 });
  expect(go.SetPaneWidth).toHaveBeenCalledExactlyOnceWith("sidebar", 300);
  expect(edge.hasAttribute("data-dragged")).toBe(false);
  move(edge, 400);
  expect(sidebar()).toBe("300px");
});

// The end of a drag can get lost, as when the button is let go while another window has come to the front. The
// edge only hears that the pointer is not its own any more, and must not follow one that has no button down.
test("a drag whose end is never heard is over when the edge loses the pointer", async () => {
  keeps();
  start();
  const edge = await vaults();
  press(edge, 256);
  move(edge, 300);
  fireEvent.lostPointerCapture(edge, { pointerId: 7 });
  expect(go.SetPaneWidth).toHaveBeenCalledExactlyOnceWith("sidebar", 300);
  expect(edge.hasAttribute("data-dragged")).toBe(false);
  move(edge, 400); // the pointer only passes
  expect(sidebar()).toBe("300px");
  // After a drag that ends as usual, the edge hears it as well. That is not a second end.
  press(edge, 300);
  move(edge, 320);
  release(edge, 320);
  fireEvent.lostPointerCapture(edge, { pointerId: 7 });
  await later(50);
  expect(go.SetPaneWidth.mock.calls).toEqual([["sidebar", 300], ["sidebar", 320]]);
});

// Text that the pointer passes would be selected, and the keyboard would leave the list for the edge.
test("a press on an edge selects no text and takes the keyboard from nothing", async () => {
  start();
  expect(fireEvent.mouseDown(await vaults())).toBe(false);
});

test("a double click puts a pane back to the width that it has by itself", async () => {
  const kept = keeps({ sidebar: 320, details: 400 });
  const user = await open("payments-prod", "db-password");
  await user.dblClick(await vaults());
  expect(go.SetPaneWidth).toHaveBeenCalledExactlyOnceWith("sidebar", 0);
  await waitFor(() => expect(sidebar()).toBe(""));
  expect(values(await vaults())).toEqual([200, 256, 480]);
  await user.dblClick(await details());
  expect(go.SetPaneWidth).toHaveBeenLastCalledWith("details", 0);
  await waitFor(() => expect(beside()).toBe(""));
  expect(values(await details())).toEqual([300, 335, 590]);
  expect(kept).toEqual({});
});

test("the keys move an edge, and Go hears of each step", async () => {
  keeps();
  const user = await open("payments-prod", "db-password");
  (await vaults()).focus();
  const step = async (key: string, pane: string, width: number) => {
    await user.keyboard(key);
    expect(go.SetPaneWidth).toHaveBeenLastCalledWith(pane, width);
    await waitFor(() => expect(pane === "sidebar" ? sidebar() : beside()).toBe(width ? `${width}px` : ""));
  };
  await step("{ArrowRight}", "sidebar", 272);
  await step("{ArrowRight}", "sidebar", 288);
  await step("{ArrowLeft}", "sidebar", 272);
  await step("{Home}", "sidebar", 200);
  await step("{End}", "sidebar", 480);
  await step("{Enter}", "sidebar", 0);
  expect(go.SetPaneWidth).toHaveBeenCalledTimes(6);
  // The edge of the details is on their left, so it goes left to make them wider.
  (await details()).focus();
  await step("{ArrowLeft}", "details", 351);
  await step("{ArrowRight}", "details", 335);
  await step("{End}", "details", 590);
  await step("{Home}", "details", 300);
  await step("{Enter}", "details", 0);
  expect(go.SetPaneWidth).toHaveBeenCalledTimes(11);
  // Nothing is kept for a key that does not move it, or that is for something else.
  await user.keyboard("{Home}{ArrowRight}{ArrowRight}{Control>}{ArrowLeft}{/Control}{Alt>}{ArrowLeft}{/Alt}a{ }");
  expect(go.SetPaneWidth).toHaveBeenCalledTimes(12);
  expect(go.SetPaneWidth).toHaveBeenLastCalledWith("details", 300);
});

// The page would scroll for the arrows, Home and End, also where the edge is as far as it goes.
test("the keys that move an edge do nothing else, and it leaves the others alone", async () => {
  keeps({ sidebar: 200 });
  start();
  const edge = await vaults();
  const taken = (key: string, more = {}) => !fireEvent.keyDown(edge, { key, ...more });
  expect(["ArrowLeft", "ArrowRight", "Home", "End", "Enter"].filter((key) => !taken(key))).toEqual([]);
  expect(["Tab", "ArrowDown", "PageDown", " ", "a"].filter((key) => taken(key))).toEqual([]);
  expect([{ ctrlKey: true }, { metaKey: true }, { altKey: true }].filter((more) => taken("ArrowRight", more))).toEqual([]);
});

// A width that was chosen in a large window is too much for a small one. It
// comes back with the room, so nothing is kept in its place.
test("a small window wins over the widths that were chosen", async () => {
  keeps({ sidebar: 480, details: 560 });
  await open("payments-prod", "db-password");
  const [side, edge] = [await vaults(), await details()];
  // The list in the middle keeps 360 pixels.
  expect([sidebar(), beside()]).toEqual(["480px", "400px"]);
  expect(values(side)).toEqual([200, 480, 480]);
  expect(values(edge)).toEqual([300, 400, 400]);
  await resize(1100); // which leaves 360 for the list, and 300 for the details at their narrowest
  expect([sidebar(), beside()]).toEqual(["440px", "300px"]);
  expect(values(side)).toEqual([200, 440, 440]);
  expect(values(edge)).toEqual([300, 300, 300]);
  // No window makes the list of vaults narrower than it is by itself.
  await resize(820);
  expect([sidebar(), beside()]).toEqual(["256px", "300px"]);
  expect(values(side)).toEqual([200, 256, 256]);
  await resize(2400);
  expect([sidebar(), beside()]).toEqual(["480px", "560px"]);
  expect(values(edge)).toEqual([300, 560, 1152]);
  await resize(6000);
  expect(values(edge)).toEqual([300, 560, 2000]); // more than that, Go does not keep
  expect(go.SetPaneWidth).not.toHaveBeenCalled();
});

test("a key at the limit of a small window keeps nothing in place of what was chosen", async () => {
  const kept = keeps({ sidebar: 480 });
  const user = start();
  await resize(1000);
  const edge = await vaults();
  expect(sidebar()).toBe("340px");
  await begun();
  edge.focus();
  await user.keyboard("{ArrowRight}{End}");
  // Nor for a drag that ends where it began. With more room, the list is as wide as it was chosen.
  press(edge, 340);
  move(edge, 300);
  move(edge, 340);
  release(edge, 340);
  expect(go.SetPaneWidth).not.toHaveBeenCalled();
  expect(kept).toEqual({ sidebar: 480 });
  await resize(1240);
  expect(sidebar()).toBe("480px");
  await resize(1000);
  // A drag starts from what the window shows.
  press(edge, 340);
  move(edge, 300);
  release(edge, 300);
  expect(go.SetPaneWidth).toHaveBeenCalledExactlyOnceWith("sidebar", 300);
});

test("a width that cannot be saved says so, and the pane is as wide as before", async () => {
  keeps({ sidebar: 300 });
  go.SetPaneWidth.mockRejectedValue(trouble(Reason.Other, { message: "the disk is full" }));
  start();
  const edge = await vaults();
  press(edge, 300);
  move(edge, 360);
  release(edge, 360);
  expect(sidebar()).toBe("360px");
  expect(await screen.findByText("The disk is full")).toBeTruthy();
  expect(sidebar()).toBe("300px");
});

// Escape closes the details, also in the middle of a drag.
test("an edge that goes away while it is dragged leaves nothing behind", async () => {
  keeps();
  const user = await open("payments-prod", "db-password");
  press(await details(), 905);
  move(await details(), 805);
  expect(beside()).toBe("435px");
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("separator", { name: "Width of the details" })).toBeNull();
  await user.click(screen.getByRole("row", { name: /^api-token\b/ }));
  expect(values(await details())).toEqual([300, 335, 590]);
  expect(beside()).toBe("");
  expect(go.SetPaneWidth).not.toHaveBeenCalled();
});

test("the details are as wide in every vault", async () => {
  keeps();
  const user = await open("payments-prod", "db-password");
  press(await details(), 905);
  move(await details(), 805);
  release(await details(), 805);
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await user.click(await screen.findByRole("row", { name: /^cookie-key\b/ }));
  await waitFor(() => expect(beside()).toBe("435px"));
  await user.dblClick(await details());
  await waitFor(() => expect(beside()).toBe(""));
  // What they were dragged to in the first vault is not held on to there.
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  expect(beside()).toBe("");
  expect(values(await details())).toEqual([300, 335, 590]);
});

// Somebody who holds an arrow key down is ahead of Go. Two saves that are on their way at once can arrive in the
// other order, and so can what Go says of the settings after each: the older width would be the one that stays.
// So Go gets one width at a time, and of those that have come meanwhile only the last.
test("the edge follows a held key at once, and Go gets one width at a time", async () => {
  const kept = keeps();
  const settings = go.Settings.getMockImplementation()!;
  const answers: (() => void)[] = [];
  go.SetPaneWidth.mockImplementation(
    (pane, width) =>
      new Promise((resolve) =>
        answers.push(() => {
          kept[pane] = width;
          resolve();
        }),
      ),
  );
  const user = start();
  await begun();
  (await vaults()).focus();
  await user.keyboard("{ArrowRight>4/}");
  expect(sidebar()).toBe("320px");
  expect(go.SetPaneWidth.mock.calls).toEqual([["sidebar", 272]]);
  // A save is over once the settings are read again.
  let read = () => {};
  go.Settings.mockImplementationOnce(() => new Promise((resolve) => (read = () => resolve(settings()))));
  await act(async () => answers[0]());
  await later(50);
  expect(go.SetPaneWidth).toHaveBeenCalledOnce();
  expect(sidebar()).toBe("320px");
  await act(async () => read());
  await later(50);
  expect(go.SetPaneWidth.mock.calls).toEqual([["sidebar", 272], ["sidebar", 320]]); // and none of those between
  expect(sidebar()).toBe("320px");
  await act(async () => answers[1]());
  await later(50);
  expect(sidebar()).toBe("320px");
  expect(kept).toEqual({ sidebar: 320 });
  expect(go.Settings).toHaveBeenCalledTimes(3);
});

test("a width that waits for Go is saved also if the one before it cannot be", async () => {
  const kept = keeps({ sidebar: 300 });
  const answers: ((fails?: boolean) => void)[] = [];
  go.SetPaneWidth.mockImplementation(
    (pane, width) =>
      new Promise((resolve, reject) =>
        answers.push((fails) => {
          if (fails) return reject(trouble(Reason.Other, { message: "the disk is full" }));
          kept[pane] = width;
          resolve();
        }),
      ),
  );
  const user = start();
  await begun();
  (await vaults()).focus();
  await user.keyboard("{ArrowRight}{ArrowRight}");
  await act(async () => answers[0](true));
  expect(await screen.findByText("The disk is full")).toBeTruthy();
  expect(sidebar()).toBe("332px");
  expect(go.SetPaneWidth.mock.calls).toEqual([["sidebar", 316], ["sidebar", 332]]);
  await act(async () => answers[1]());
  await later(50);
  expect(sidebar()).toBe("332px");
  expect(kept).toEqual({ sidebar: 332 });
});
