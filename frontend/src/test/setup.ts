import { act, cleanup, configure, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createElement } from "react";
import { afterEach, beforeEach, expect, vi } from "vitest";
import App from "../App";
import { reset } from "./go";

vi.mock("../../bindings/github.com/IstvanCsVarga/strongroom/internal/app/service", async () => (await import("./go")).wails);

// jsdom has no dialogs and no layout, and nothing there can hold on to the pointer.
HTMLDialogElement.prototype.showModal = function () {
  this.open = true;
};
HTMLDialogElement.prototype.close = function () {
  this.open = false;
};
Element.prototype.scrollIntoView = () => {};
Element.prototype.setPointerCapture = () => {};
globalThis.ResizeObserver = class {
  observe() {}
  unobserve() {}
  disconnect() {}
};

configure({ asyncUtilTimeout: 2000 });

beforeEach(() => {
  // Time goes on by itself, and tests can jump ahead with later().
  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.setSystemTime("2026-06-01T12:00:00Z");
  globalThis.matchMedia = vi.fn(() => ({ matches: false, addEventListener() {}, removeEventListener() {} }) as unknown as MediaQueryList);
  reset();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

export const later = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

/** start opens the window and returns the person in front of it. */
export function start() {
  render(createElement(App));
  return userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
}

/**
 * begun waits until the window has given the keyboard to the search for vaults, which it does once at the start, a
 * moment after the vaults are in sight. What a test gives the keyboard to before that loses it again.
 */
export const begun = () => waitFor(() => expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find a vault" })));

/** open starts the app and opens a vault, and an item in it if given. */
export async function open(vault: string, item?: string) {
  const user = start();
  await user.click(await screen.findByRole("button", { name: vault }));
  if (item) await user.click(await screen.findByRole("row", { name: new RegExp(`^${item}\\b`) }));
  return user;
}
