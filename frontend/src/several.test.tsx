import { act, screen, waitFor, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { expect, test } from "vitest";
import { Kind } from "./api";
import { contents, go, item } from "./test/go";
import { open } from "./test/setup";

const grid = () => screen.getByRole("grid", { name: "Contents of payments-prod" });
const row = (name: string) => screen.findByRole("row", { name: new RegExp(`^${name}\\b`) });
const selected = () => screen.queryAllByRole("row", { selected: true }).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim().replace(" Disabled", ""));
const bar = () => screen.queryByRole("toolbar", { name: "Selected items" });
const button = (name: string) => within(bar()!).getByRole("button", { name });
const off = (name: string) => [button(name).getAttribute("aria-disabled"), button(name).title];
const box = () => within(screen.getByRole("dialog"));
const news = () => screen.getAllByRole("status").map((s) => s.textContent).join(" ");
const nobody = "This is for secrets that do not belong to a certificate. None is selected.";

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
  expect(within(bar()!).getAllByRole("button").map((b) => b.getAttribute("aria-label") ?? b.textContent)).toEqual(["Clear selection", "Copy to a vault…", "Save to a file…"]);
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
  for (const name of ["Copy to a vault…", "Save to a file…"]) expect(off(name), name).toEqual(["false", ""]);
  await pick(user, "signing", "db-password", "pay");
  expect(bar()!.textContent).toMatch(/^3 selected The buttons are for 1 secret\.Copy/);
  expect(within(bar()!).getByText("The buttons are for 1 secret.").title).toBe("Keys, certificates and the secrets of certificates stay as they are.");
  await pick(user, "signing", "left-behind", "pay");
  expect(bar()!.textContent).toMatch(/^3 selected The buttons are for none of them\.Copy/);
  for (const name of ["Copy to a vault…", "Save to a file…"]) {
    expect(off(name), name).toEqual(["true", nobody]);
    await user.click(button(name));
  }
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.ExportSecrets).not.toHaveBeenCalled();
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
