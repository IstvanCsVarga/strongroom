import { act, screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { Kind, Reason } from "./api";
import { contents, days, go, item, trouble } from "./test/go";
import { later, open } from "./test/setup";

const current = "2".repeat(32);
const older = "1".repeat(32);
const details = (name = "db-password") => within(screen.getByRole("region", { name }));
const offer = () => screen.queryByRole("button", { name: "Make current" });
const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const never = () => new Promise<never>(() => {});

test("an older version becomes the current one, and the window never asks for its value", async () => {
  const user = await open("payments-prod", "db-password");
  await screen.findByTitle(current);
  expect(offer()).toBeNull(); // the current one is that already
  await user.click(screen.getByTitle(older));
  const from = screen.getByTitle(older).querySelector("span")!.textContent;
  expect(from).toMatch(/\d{4}/); // the day on which it was made
  let answer!: () => void;
  const real = go.MakeCurrent.getMockImplementation()!;
  go.MakeCurrent.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))) as never);
  await user.click(details().getByRole("button", { name: "Make current" }));
  const waiting = details().getByRole("button", { name: "Asking Azure…" });
  expect(waiting.getAttribute("aria-disabled")).toBe("true");
  await user.click(waiting); // once is enough
  expect(go.MakeCurrent).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", older);
  const reads = go.Items.mock.calls.length;
  const versions = go.Versions.mock.calls.length;
  await act(async () => answer());
  // The window shows the current version again, which is the new one.
  await waitFor(() => expect(offer()).toBeNull());
  expect(screen.getByTitle(older).getAttribute("aria-pressed")).toBe("false");
  const notice = screen.getByText(`db-password has its value from ${from} again.`);
  expect(notice.closest("[role=status]")).toBeTruthy();
  await waitFor(() => expect(go.Versions.mock.calls.length).toBeGreaterThan(versions));
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
  expect(go.Reveal).not.toHaveBeenCalled();
  expect(go.Copy).not.toHaveBeenCalled();
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  expect(screen.queryByText(/has its value from/)).toBeNull();
});

test("nothing changes after a no", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  go.MakeCurrent.mockResolvedValueOnce(null);
  const reads = go.Items.mock.calls.length;
  await user.click(details().getByRole("button", { name: "Make current" }));
  expect(await details().findByRole("button", { name: "Make current" })).toBeTruthy();
  expect(screen.getByTitle(older).getAttribute("aria-pressed")).toBe("true");
  expect(screen.queryByText(/has its value from/)).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(go.Items.mock.calls.length).toBe(reads);
});

test("people hear why an older version cannot come back, next to it", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  for (const [reason, text] of [
    [Reason.NoRole, /Key Vault Secrets Officer/],
    [Reason.NoPolicy, /the permissions Get and Set\./],
    [Reason.Disabled, /Azure only gives out values that are enabled\. To bring this one back, enable it first, with Edit\. You can switch it off again afterwards\./],
    [Reason.Unsure, /may be the current one by now/],
    [Reason.Other, /azure says other/i],
  ] as const) {
    go.MakeCurrent.mockRejectedValueOnce(trouble(reason));
    await user.click(details().getByRole("button", { name: "Make current" }));
    await waitFor(() => expect(details().getByRole("alert").textContent).toMatch(text));
    expect(screen.queryByText(/has its value from/)).toBeNull();
  }
  // Go can begin what it says with the name of the secret, which is spelled as it is.
  go.MakeCurrent.mockRejectedValueOnce(trouble(Reason.Other, { message: "db-password has no newer version than this one, so it is the current one already" }));
  await user.click(details().getByRole("button", { name: "Make current" }));
  await waitFor(() => expect(details().getByRole("alert").textContent).toBe("That did not workdb-password has no newer version than this one, so it is the current one already"));
  // It is about this version, and about now.
  await user.click(screen.getByTitle(current));
  expect(details().queryByRole("alert")).toBeNull();
  await user.click(screen.getByTitle(older));
  expect(details().getByRole("alert")).toBeTruthy();
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  await user.click(await screen.findByTitle(older));
  expect(details().queryByRole("alert")).toBeNull();
  await user.click(details().getByRole("button", { name: "Make current" }));
  await screen.findByText(/has its value from/);
  expect(screen.queryByRole("alert")).toBeNull();
});

// It can have worked all the same, and somebody else may have been faster.
test.each([
  [Reason.Unsure, true],
  [Reason.NotFound, true],
  [Reason.Other, true],
  // Whoever is told to enable it needs to see it as it is, to do that.
  [Reason.Disabled, true],
  [Reason.NoRole, false],
  [Reason.Throttled, false],
])("after %s the vault is read again: %s", async (reason, again) => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  await later(300);
  const reads = go.Items.mock.calls.length;
  const versions = go.Versions.mock.calls.length;
  go.MakeCurrent.mockRejectedValueOnce(trouble(reason));
  await user.click(await details().findByRole("button", { name: "Make current" }));
  await details().findByRole("alert");
  await later(300);
  expect(go.Items.mock.calls.length > reads).toBe(again);
  expect(go.Versions.mock.calls.length > versions).toBe(again);
});

// What comes back without a word of Go's, such as a crash in Go, is no answer of Go's: nobody knows how far the change has come.
test("an older value made current that ends without a word of Go's is one without a clear answer, and the vault is read again", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  await later(300);
  const reads = go.Items.mock.calls.length;
  const versions = go.Versions.mock.calls.length;
  go.MakeCurrent.mockRejectedValueOnce(new Error("runtime error: index out of range"));
  await user.click(await details().findByRole("button", { name: "Make current" }));
  expect((await details().findByRole("alert")).textContent).toMatch(/^It is not clear whether that workedA copy of this version may be the current one by now\. Look at the versions before you try again\./);
  await waitFor(() => expect(go.Items.mock.calls.length).toBeGreaterThan(reads));
  await waitFor(() => expect(go.Versions.mock.calls.length).toBeGreaterThan(versions));
});

// Go asks one question at a time, but only one secret is waiting for its answer.
test("only the secret that waits for Azure says so", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  go.MakeCurrent.mockImplementationOnce(never);
  await user.click(details().getByRole("button", { name: "Make current" }));
  await details().findByRole("button", { name: "Asking Azure…" });
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  await user.click(await details("api-token").findByTitle(older));
  const other = details("api-token").getByRole("button", { name: "Make current" });
  expect(other.getAttribute("aria-disabled")).not.toBe("true");
  await user.click(other);
  expect(go.MakeCurrent).toHaveBeenCalledTimes(1);
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  await user.click(await details().findByTitle(older));
  expect(details().getByRole("button", { name: "Asking Azure…" })).toBeTruthy();
});

test("whoever has turned to another version meanwhile goes on looking at it", async () => {
  const oldest = "0".repeat(32);
  const two = go.Versions.getMockImplementation()!;
  go.Versions.mockImplementation(async (...args) => {
    const all = (await two(...args))!;
    return [...all, { ...all[1], version: oldest, created: days(-500) }];
  });
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  let answer!: () => void;
  const real = go.MakeCurrent.getMockImplementation()!;
  go.MakeCurrent.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))) as never);
  await user.click(details().getByRole("button", { name: "Make current" }));
  await user.click(screen.getByTitle(oldest));
  await act(async () => answer());
  await screen.findByText(/has its value from/);
  await later(300);
  expect(screen.getByTitle(oldest).getAttribute("aria-pressed")).toBe("true");
  expect(offer()).toBeTruthy(); // for the one that they look at
});

// The vault takes its time, and what Azure has just said is known already.
test("the copy is shown before the vault has been read again", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  go.Items.mockImplementation(never);
  go.Versions.mockImplementation(never);
  go.MakeCurrent.mockResolvedValueOnce({ ...item(Kind.Secret, "db-password"), version: "3".repeat(32), contentType: "text/restored", created: days(0), updated: days(0) });
  await user.click(details().getByRole("button", { name: "Make current" }));
  await screen.findByText(/has its value from/);
  expect(details().getByText("text/restored")).toBeTruthy();
});

// The copy can lack what the search has found the secret by.
test("a search does not hide a secret whose older version has just come back", async () => {
  contents["payments-prod"] = ["a", "b"].map((name) => item(Kind.Secret, name, { tags: { team: "payments" } }));
  go.FindItems.mockImplementation(async (name, query) =>
    contents[name].filter((i) => [i.name, ...Object.entries(i.tags ?? {}).flat()].some((text) => text!.includes(query))).map((i) => `${i.kind}/${i.name}`),
  );
  go.MakeCurrent.mockImplementationOnce(async (vault, name) => {
    const made = { ...item(Kind.Secret, name), created: days(0), updated: days(0) };
    contents[vault] = contents[vault].map((i) => (i.name === name ? made : i));
    return { ...made, version: "3".repeat(32) };
  });
  const user = await open("payments-prod");
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "payments");
  await waitFor(() => expect(rows()).toEqual(["a", "b"]));
  await user.click(screen.getByRole("row", { name: /^a\b/ }));
  await user.click(await details("a").findByTitle(older));
  await user.click(details("a").getByRole("button", { name: "Make current" }));
  await screen.findByText(/a has its value from/);
  await later(1000);
  expect(rows()).toEqual(["a", "b"]);
  expect(screen.getByRole("region", { name: "a" })).toBeTruthy();
});

test("only older versions of secrets that people look after can come back", async () => {
  contents["payments-prod"] = [item(Kind.Key, "signing"), item(Kind.Certificate, "pay"), item(Kind.Secret, "lost", { managed: true }), item(Kind.Secret, "db-password")];
  const user = await open("payments-prod");
  for (const name of ["signing", "pay", "lost"]) {
    await user.click(await screen.findByRole("row", { name: new RegExp(`^${name}`) }));
    await user.click(await details(name).findByTitle(older));
    await later(300);
    expect(offer(), name).toBeNull();
  }
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  await user.click(await details().findByTitle(current));
  expect(offer()).toBeNull();
  await user.click(details().getByTitle(older));
  expect(offer()).toBeTruthy();
});
