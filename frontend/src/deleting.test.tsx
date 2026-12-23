import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, onTestFinished, test, vi } from "vitest";
import { Kind, Reason } from "./api";
import { cancelled, contents, days, go, item, trouble } from "./test/go";
import { later, open, start } from "./test/setup";

const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const remove = () => screen.findByRole("button", { name: "Delete secret" });
const box = () => within(screen.getByRole("dialog"));
const closed = () => waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
const bin = async (user: ReturnType<typeof start>) => {
  await user.click(await screen.findByRole("button", { name: "Deleted items" }));
  await box().findByText("old-login");
};
/** twice has Azure say the same about the deleted secrets whenever it is asked, as it does. Only the time of its deletion tells one that was purged. */
const twice = () =>
  go.DeletedSecrets.mockResolvedValue([
    { name: "old-login", deleted: days(-3), until: days(87), protected: false },
    { name: "older-login", deleted: days(-80), until: null, protected: false },
  ]);
/** leave closes the dialog with its button, or as Escape does. */
const leave = async (user: ReturnType<typeof start>, way = "Close") => {
  if (way === "Close") return user.click(box().getByRole("button", { name: "Close" }));
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  if (!fireEvent(dialog, new Event("cancel", { cancelable: true }))) return;
  dialog.close();
  fireEvent(dialog, new Event("close"));
};

test("a deleted secret leaves the list, and the window says how to get it back", async () => {
  const user = await open("payments-prod", "db-password");
  const reads = go.Items.mock.calls.length;
  let answer!: (yes: boolean) => void;
  go.DeleteSecret.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await user.click(await remove());
  await user.click(screen.getByRole("button", { name: "Asking Azure…" })); // once is enough
  expect(go.DeleteSecret).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password");
  go.Items.mockImplementation(() => new Promise(() => {})); // it does not take the whole list to see that
  await act(async () => answer(true));
  expect(rows()).not.toContain("db-password");
  expect(rows()).toHaveLength(4);
  expect(screen.queryByRole("region", { name: "db-password" })).toBeNull();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
  const notice = screen.getByText("db-password was deleted.", { exact: false }).closest("p")!;
  expect(notice.closest("[role=status]")).toBeTruthy();
  await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
  expect(screen.getByRole("dialog", { name: "Deleted items in payments-prod" })).toBeTruthy();
  await user.click(box().getByRole("button", { name: "Close" }));
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  expect(screen.queryByText(/was deleted/)).toBeNull();
});

// Its address is still what the window was asked for.
test("a secret that was opened by its address is not missed once it is deleted", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await user.click(screen.getByRole("searchbox", { name: "Find a vault" }));
  await user.paste("https://payments-prod.vault.azure.net/secrets/db-password");
  await user.keyboard("{Enter}");
  await user.click(await remove());
  await screen.findByText(/was deleted/);
  await waitFor(() => expect(rows()).toHaveLength(4));
  expect(screen.queryByText(/There is no secret/)).toBeNull();
});

test("deleting a secret does not open another one", async () => {
  const user = await open("payments-prod", "api-token");
  const search = screen.getByRole("searchbox", { name: "Find a vault" });
  await user.click(search);
  await user.paste("https://payments-prod.vault.azure.net/secrets/db-password");
  await user.keyboard("{Enter}");
  await screen.findByRole("region", { name: "db-password" });
  await user.click(await remove());
  await screen.findByText(/db-password was deleted/);
  expect(screen.queryByRole("region")).toBeNull();
});

test("nothing is gone after a no", async () => {
  const user = await open("payments-prod", "db-password");
  go.DeleteSecret.mockResolvedValueOnce(false);
  await user.click(await remove());
  expect(await remove()).toBeTruthy();
  expect(rows()).toHaveLength(5);
  expect(screen.queryByText(/was deleted/)).toBeNull();
});

test("people hear why a secret cannot be deleted, next to it", async () => {
  const user = await open("payments-prod", "db-password");
  const details = () => within(screen.getByRole("region", { name: "db-password" }));
  for (const [reason, text] of [
    [Reason.NoRole, /Key Vault Secrets Officer/],
    [Reason.NoPolicy, /Ask someone who manages it for the permissions List and Delete\./], // Go lists the versions before it deletes
    [Reason.Unsure, /The secret may be gone/],
    [Reason.Other, /azure says other/i],
  ] as const) {
    go.DeleteSecret.mockRejectedValueOnce(trouble(reason));
    await user.click(await remove());
    expect((await details().findByRole("alert")).textContent).toMatch(text);
    expect(rows()).toHaveLength(5);
  }
  // It is about this one, and about now.
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  expect(within(screen.getByRole("region", { name: "api-token" })).queryByRole("alert")).toBeNull();
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  await user.click(await remove());
  await waitFor(() => expect(rows()).toHaveLength(4));
  expect(screen.queryByRole("alert")).toBeNull();
});

// It can have worked all the same.
test("a deletion without a clear answer has the vault read again", async () => {
  const user = await open("payments-prod", "db-password");
  go.DeleteSecret.mockImplementationOnce(async (vault) => {
    contents[vault] = contents[vault].filter((i) => i.name !== "db-password");
    throw trouble(Reason.Unsure);
  });
  await user.click(await remove());
  await waitFor(() => expect(rows()).not.toContain("db-password"));
});

test("a key, a certificate and the secret of a certificate are not deleted as secrets are", async () => {
  contents["payments-prod"] = [item(Kind.Key, "signing"), item(Kind.Certificate, "pay"), item(Kind.Secret, "lost", { managed: true })];
  const user = await open("payments-prod");
  for (const name of ["signing", "pay", "lost"]) {
    await user.click(await screen.findByRole("row", { name: new RegExp(`^${name}`) }));
    await screen.findByRole("region", { name });
    await later(300);
    expect(screen.queryByRole("button", { name: "Delete secret" }), name).toBeNull();
  }
});

test("a deleted secret is brought back, and opened", async () => {
  const user = await open("payments-prod");
  await user.type(await screen.findByRole("searchbox", { name: "Find in payments-prod" }), "sign");
  await bin(user);
  const [first, second] = box().getAllByRole("listitem");
  expect(first.textContent).toMatch(/old-login.*Deleted 3 days ago, gone for good on /);
  expect(second.textContent).toMatch(/older-login.*Deleted 3 months ago/);
  expect(second.textContent).not.toMatch(/for good/);
  let answer!: () => void;
  const real = go.RecoverSecret.getMockImplementation()!;
  go.RecoverSecret.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))) as never);
  await user.click(within(first).getByRole("button", { name: "Bring old-login back" }));
  await user.click(within(second).getByRole("button", { name: "Bring older-login back" })); // one at a time
  expect(go.RecoverSecret).toHaveBeenCalledExactlyOnceWith("payments-prod", "old-login");
  // Go asks first, and the answer may be a no.
  expect(box().getByRole("status").textContent).toBe("Bringing old-login back after your yes…");
  await act(async () => answer());
  await closed();
  expect(await screen.findByRole("region", { name: "old-login" })).toBeTruthy();
  expect(rows()).toHaveLength(6);
  expect(screen.getByText("old-login is back.").closest("[role=status]")).toBeTruthy();
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  expect(screen.queryByText("old-login is back.")).toBeNull();
});

test("after a no the deleted secrets stay where they are", async () => {
  const user = await open("payments-prod");
  await bin(user);
  go.RecoverSecret.mockResolvedValueOnce(false);
  await user.click(box().getByRole("button", { name: "Bring old-login back" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe(""));
  go.RecoverSecret.mockRejectedValueOnce(trouble(Reason.NotFound));
  await user.click(box().getByRole("button", { name: "Bring old-login back" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/may have brought it back/);
  go.RecoverSecret.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(box().getByRole("button", { name: "Bring old-login back" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/the permission Recover/);
});

// Azure can take minutes for it. Giving up would cut it off there, and nobody would hear what has come of it.
test("a bring-back that is on its way goes on when the deleted items are closed, and the vault says that it is back", async () => {
  const user = await open("payments-prod", "db-password");
  const real = go.RecoverSecret.getMockImplementation()!;
  for (const [way, name] of [
    ["Close", "old-login"],
    ["Escape", "older-login"],
  ]) {
    await bin(user);
    let answer!: () => void;
    go.RecoverSecret.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))) as never);
    await user.click(box().getByRole("button", { name: `Bring ${name} back` }));
    const reads = go.Items.mock.calls.length;
    await leave(user, way);
    await closed();
    expect(cancelled, way).not.toContain("RecoverSecret");
    expect(go.Items.mock.calls.length, way).toBe(reads); // there is nothing to look for yet
    await act(async () => answer());
    expect(screen.getByText(`${name} is back.`).closest("[role=status]"), way).toBeTruthy();
    await waitFor(() => expect(rows(), way).toContain(name));
    // Whoever has left is at something else by now, and stays there.
    expect(screen.queryByRole("dialog"), way).toBeNull();
    expect(screen.getByRole("region", { name: "db-password" }), way).toBeTruthy();
    expect(screen.getByRole("row", { selected: true }).textContent, way).toContain("db-password");
  }
});

// They close by themselves for whoever has waited in front of them. Whoever has closed them and opened them again
// meanwhile is reading the list, and has asked for nothing since.
test.each([
  ["a secret", "Bring old-login back", go.RecoverSecret, go.DeletedSecrets, "old-login is back."],
  ["a key", "Bring the key old-signing back", go.RecoverKey, go.DeletedKeys, "The key old-signing is back."],
  ["a certificate", "Bring the certificate old-site back", go.RecoverCertificate, go.DeletedCertificates, "The certificate old-site is back, with its key and its secret."],
] as const)("a bring-back of %s that ends after the deleted items were closed and opened again leaves them open, and they say that it is back", async (kind, name, call, list, says) => {
  const user = await open("payments-prod", "db-password");
  everything();
  await bin(user);
  let answer!: () => void;
  const real = call.getMockImplementation()!;
  call.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))) as never);
  await user.click(await box().findByRole("button", { name }));
  await leave(user);
  await closed();
  await bin(user);
  await box().findByText("old-site");
  expect(box().getAllByRole("listitem")).toHaveLength(4);
  const lists = list.mock.calls.length;
  list.mockResolvedValue((await list.getMockImplementation()!("payments-prod"))!.filter((d) => !name.includes(d.name))); // Azure does not keep it any more
  await act(async () => answer());
  expect(screen.getByRole("dialog", { name: "Deleted items in payments-prod" })).toBeTruthy();
  expect(box().getByRole("status").textContent).toBe(says);
  // Its kind is read again, and the list is what Azure keeps now.
  await waitFor(() => expect(box().getAllByRole("listitem")).toHaveLength(3));
  expect(list.mock.calls.length).toBe(lists + 1);
  expect(box().queryByRole("button", { name })).toBeNull();
  // What is purged next is what the dialog says then. One of the three goes on to that.
  if (kind === "a secret") {
    await user.click(box().getByRole("button", { name: "Purge older-login" }));
    await waitFor(() => expect(box().getByRole("status").textContent).toBe("older-login was purged. Its name is free again."));
  }
  // The vault behind it was read again, and the next time begins without any of this.
  await leave(user);
  await closed();
  await waitFor(() => expect(rows()).toContain(name.split(" ").at(-2)));
  await user.click(screen.getByTitle("Deleted items"));
  expect(box().getByRole("status").textContent).toBe("");
});

// What is back is not deleted any more, and what is purged cannot be brought back.
test("once something is back or purged, the vault does not go on saying that it was deleted and can be brought back", async () => {
  for (const [secret, change, call, done, waits] of [
    ["db-password", "Bring db-password back", go.RecoverSecret, "db-password is back.", false],
    ["api-token", "Purge api-token", go.PurgeSecret, "api-token was purged. Its name is free again.", false],
    ["old-token", "Purge old-token", go.PurgeSecret, "old-token was purged. Its name is free again.", true],
  ] as const) {
    const user = await open("payments-prod", secret);
    await user.click(await remove());
    const was = `${secret} was deleted. For a while it can be brought back.`;
    const notice = (await screen.findByText(was)).closest("p")!;
    go.DeletedSecrets.mockResolvedValue([{ name: secret, deleted: days(0), until: days(90), protected: false }]);
    await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
    let answer!: () => void;
    const real = call.getMockImplementation()!;
    call.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))) as never);
    await user.click(await box().findByRole("button", { name: change }));
    // Somebody waits in front of the deleted items, or has closed them before the answer is there.
    if (waits) {
      await act(async () => answer());
      await waitFor(() => expect(box().getByRole("status").textContent).toBe(done));
      await leave(user);
      await closed();
    } else {
      await leave(user);
      await closed();
      expect(screen.getByText(was), change).toBeTruthy(); // which is still so
      await act(async () => answer());
      expect(screen.getByText(done).closest("[role=status]"), change).toBeTruthy();
    }
    expect(screen.queryByText(was), change).toBeNull();
    // What the deleted items have told the vault goes when they are opened, and nothing comes back in its place.
    await user.click(screen.getByTitle("Deleted items"));
    await leave(user);
    await closed();
    expect(screen.queryByText(/was deleted/), change).toBeNull();
    cleanup();
  }
});

// The deleted items say which thing was purged. A key can have the name of a secret, and to Azure a name is the same one in any capitals.
test("what is purged ends the news of the deletion of that thing alone, of its kind, in whichever capitals the deleted items name it", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await remove());
  const was = "db-password was deleted. For a while it can be brought back.";
  const notice = (await screen.findByText(was)).closest("p")!;
  go.DeletedSecrets.mockResolvedValue([
    { name: "old-login", deleted: days(-3), until: days(87), protected: false },
    { name: "DB-Password", deleted: days(0), until: days(90), protected: false },
  ]);
  go.DeletedKeys.mockResolvedValue([{ name: "db-password", deleted: days(-2), until: days(88), protected: false }]);
  await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
  for (const [purge, done, there] of [
    ["Purge old-login", "old-login was purged. Its name is free again.", true],
    ["Purge the key db-password", "The key db-password was purged. Its name is free again.", true],
    ["Purge DB-Password", "DB-Password was purged. Its name is free again.", false],
  ] as const) {
    await user.click(await box().findByRole("button", { name: purge }));
    await waitFor(() => expect(box().getByRole("status").textContent).toBe(done));
    expect(!!screen.queryByText(was), purge).toBe(there);
  }
});

// Somebody else can bring it back as well, from another window. Only the list tells that: a whole one that has the
// secret again. Azure can list a deleted thing for a moment, so the reading that the deletion has asked for does not count.
test("a later list that has the secret again ends the news that it was deleted and can be brought back, and the reading after the deletion does not", async () => {
  const user = await open("payments-prod", "db-password");
  const refresh = () => user.click(screen.getByRole("button", { name: "Refresh" }));
  const was = "db-password was deleted. For a while it can be brought back.";
  go.DeleteSecret.mockResolvedValueOnce(true); // Azure has deleted it, and still lists it
  await user.click(await remove());
  await screen.findByText(was);
  await waitFor(() => expect(rows()).toContain("db-password"));
  await later(100);
  expect(screen.getByText(was)).toBeTruthy();
  // A reading without it leaves the news, and so does a list that cannot be read: it says nothing.
  const kept = contents["payments-prod"];
  contents["payments-prod"] = kept.filter((i) => i.name !== "db-password");
  await refresh();
  await waitFor(() => expect(rows()).not.toContain("db-password"));
  await later(100);
  expect(screen.getByText(was)).toBeTruthy();
  contents["payments-prod"] = kept; // somebody brings it back
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] !== Kind.Secret) return real(...args);
    if (args[2]) throw trouble(Reason.Unreachable);
    return { ...(await real(...args)), next: "more" }; // the first page has it, and the next one does not come
  });
  await refresh();
  await screen.findByText(/^Secrets are incomplete\./);
  await later(100);
  expect(screen.getByText(was)).toBeTruthy();
  go.Items.mockImplementation(real);
  await refresh();
  await waitFor(() => expect(rows()).toContain("db-password"));
  await waitFor(() => expect(screen.queryByText(/was deleted/)).toBeNull());
});

// A purge or a bring-back without a clear answer may have worked, and one that finds no such deleted secret says that
// somebody else has purged it or brought it back. Nobody knows then whether it can still be brought back.
test.each([
  ["a purge without a clear answer, in front of it", "Purge db-password", go.PurgeSecret, Reason.Unsure, false, true],
  ["a purge without a clear answer, closed", "Purge db-password", go.PurgeSecret, Reason.Unsure, false, false],
  ["a purge that finds no such secret, in front of it", "Purge db-password", go.PurgeSecret, Reason.NotFound, false, true],
  ["a purge that goes wrong without a reason of Go's, closed", "Purge db-password", go.PurgeSecret, Reason.Other, false, false],
  ["a purge that the vault refuses, in front of it", "Purge db-password", go.PurgeSecret, Reason.NoPolicy, true, true],
  ["a bring-back without a clear answer, in front of it", "Bring db-password back", go.RecoverSecret, Reason.Unsure, false, true],
  ["a bring-back without a clear answer, closed", "Bring db-password back", go.RecoverSecret, Reason.Unsure, false, false],
  ["a bring-back that finds no such secret, closed", "Bring db-password back", go.RecoverSecret, Reason.NotFound, false, false],
  ["a bring-back that the vault refuses, closed", "Bring db-password back", go.RecoverSecret, Reason.NoPolicy, true, false],
  ["a purge that ends without a word of Go's, in front of it", "Purge db-password", go.PurgeSecret, null, false, true],
  ["a bring-back that ends without a word of Go's, closed", "Bring db-password back", go.RecoverSecret, null, false, false],
] as const)("a purge or a bring-back that leaves open what has become of the secret ends the news that it can be brought back, and a clear no leaves it: %s", async (_, change, call, reason, stays, waits) => {
  const user = await open("payments-prod", "db-password");
  await user.click(await remove());
  const was = "db-password was deleted. For a while it can be brought back.";
  const notice = (await screen.findByText(was)).closest("p")!;
  go.DeletedSecrets.mockResolvedValue([{ name: "db-password", deleted: days(0), until: days(90), protected: false }]);
  await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
  let answer!: (e: Error) => void;
  call.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)));
  await user.click(await box().findByRole("button", { name: change }));
  // Somebody waits in front of the deleted items, or has closed them before the answer is there.
  if (!waits) {
    await leave(user);
    await closed();
    expect(screen.getByText(was)).toBeTruthy(); // which is still so
  }
  await act(async () => answer(reason ? trouble(reason) : new Error("runtime error: index out of range")));
  if (waits) {
    await box().findByRole("alert");
    await leave(user);
    await closed();
  }
  await later(100);
  expect(rows()).not.toContain("db-password"); // no list has it
  expect(!!screen.queryByText(was)).toBe(stays);
});

// What is done afterwards says nothing about the bring-back before it, which may have got through.
test("closing looks at the vault after a bring-back that may have worked, whatever came after it", async () => {
  const user = await open("payments-prod");
  await bin(user);
  go.RecoverSecret.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(box().getByRole("button", { name: "Bring old-login back" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/The secret may be back/);
  await user.click(box().getByRole("button", { name: "Purge older-login" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("older-login was purged. Its name is free again."));
  expect(box().queryByRole("alert")).toBeNull();
  const reads = go.Items.mock.calls.length;
  await user.click(box().getByRole("button", { name: "Close" }));
  await closed();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
});

test("a purged secret leaves the deleted ones, and the window says that its name is free", async () => {
  const user = await open("payments-prod");
  await bin(user);
  expect(box().queryByText(/purge protection/)).toBeNull();
  let answer!: () => void;
  go.PurgeSecret.mockImplementationOnce(() => new Promise((resolve) => (answer = () => resolve(true))) as never);
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await user.click(box().getByRole("button", { name: "Purge older-login" })); // one at a time
  await user.click(box().getByRole("button", { name: "Bring older-login back" }));
  expect(go.PurgeSecret).toHaveBeenCalledExactlyOnceWith("payments-prod", "old-login");
  expect(go.RecoverSecret).not.toHaveBeenCalled();
  expect(box().getByRole("status").textContent).toBe("Purging old-login after your yes…");
  await act(async () => answer());
  expect(box().getByRole("status").textContent).toBe("old-login was purged. Its name is free again.");
  expect(box().getAllByRole("listitem").map((li) => within(li).getByRole("button", { name: /^Purge/ }).getAttribute("aria-label"))).toEqual(["Purge older-login"]);
  // The vault itself has not changed.
  const reads = go.Items.mock.calls.length;
  await user.click(box().getByRole("button", { name: "Close" }));
  await closed();
  expect(go.Items.mock.calls.length).toBe(reads);
});

// A purged thing is told by its kind, its name and the time when it was deleted, as Go tells it.
test("a purged secret stays out of the list, and another one of its name that is deleted later shows", async () => {
  const user = await open("payments-prod");
  const first = { name: "old-login", deleted: days(-3), until: days(87), protected: false };
  const other = { name: "older-login", deleted: days(-80), until: null, protected: false };
  go.DeletedSecrets.mockResolvedValue([first, other]);
  await bin(user);
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await waitFor(() => expect(box().getAllByRole("listitem")).toHaveLength(1));
  // Azure's list can still have it for a moment. The list is read again after a purge that failed.
  const lists = go.DeletedSecrets.mock.calls.length;
  go.PurgeSecret.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(box().getByRole("button", { name: "Purge older-login" }));
  await waitFor(() => expect(go.DeletedSecrets.mock.calls.length).toBe(lists + 1));
  await later(10);
  expect(box().getAllByRole("listitem")).toHaveLength(1);
  // Its name is free at once, so another secret can have it and be deleted meanwhile.
  go.DeletedSecrets.mockResolvedValue([{ ...first, deleted: days(0), until: days(90) }, other]);
  go.PurgeSecret.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(box().getByRole("button", { name: "Purge older-login" }));
  await waitFor(() => expect(box().getAllByRole("listitem").map((li) => li.textContent)).toEqual([expect.stringMatching(/^old-loginSecretDeleted just now/), expect.stringMatching(/^older-login/)]));
});

// The row that had the keyboard is gone then. Without a mouse, people would be outside the dialog.
test("after a purge by keyboard, the keyboard is at Close", async () => {
  const user = await open("payments-prod");
  await bin(user);
  box().getByRole("button", { name: "Purge old-login" }).focus();
  await user.keyboard("{Enter}");
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("old-login was purged. Its name is free again."));
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Close" }));
  // What is not lost stays where it is.
  go.PurgeSecret.mockResolvedValueOnce(false);
  const other = box().getByRole("button", { name: "Purge older-login" });
  await user.click(other);
  await waitFor(() => expect(other.getAttribute("aria-disabled")).toBe("false"));
  expect(go.PurgeSecret).toHaveBeenCalledTimes(2);
  expect(document.activeElement).toBe(other);
});

test("a purge that was not made says why, and none is sent twice", async () => {
  const user = await open("payments-prod");
  await bin(user);
  go.PurgeSecret.mockResolvedValueOnce(false);
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe(""));
  expect(box().getAllByRole("listitem")).toHaveLength(2);
  // Somebody who may delete may not always purge. Whatever went wrong, the list is read again: it may not show what is there any more.
  const lists = go.DeletedSecrets.mock.calls.length;
  go.PurgeSecret.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/You may not purge here.*the permission Purge/);
  await waitFor(() => expect(go.DeletedSecrets.mock.calls.length).toBe(lists + 1));
  go.PurgeSecret.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/You may not purge here.*Key Vault Secrets Officer/));
  await waitFor(() => expect(go.DeletedSecrets.mock.calls.length).toBe(lists + 2));
  // Without a clear answer the user decides what is next.
  go.PurgeSecret.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/It is not clear whether that worked.*may be purged/));
  await waitFor(() => expect(go.DeletedSecrets.mock.calls.length).toBe(lists + 3));
  go.PurgeSecret.mockRejectedValueOnce(trouble(Reason.NotFound));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/purged it or brought it back/));
  await waitFor(() => expect(go.DeletedSecrets.mock.calls.length).toBe(lists + 4));
  expect(go.PurgeSecret).toHaveBeenCalledTimes(5);
});

// Go looks once more after the yes, and what it finds can be another thing than the list shows.
test("a purge of something that has changed meanwhile shows what is there now", async () => {
  const user = await open("payments-prod");
  await bin(user);
  const lists = go.DeletedSecrets.mock.calls.length;
  go.PurgeSecret.mockImplementationOnce(async () => {
    // Somebody has brought it back, and deleted it once more.
    go.DeletedSecrets.mockResolvedValue([{ name: "old-login", deleted: days(0), until: days(90), protected: false }]);
    throw trouble(Reason.Other, { message: "old-login has changed meanwhile, so it was not purged. Look at it once more" });
  });
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/^That did not work\s*old-login has changed meanwhile, so it was not purged/); // its name is spelled as it is
  await waitFor(() => expect(box().getAllByRole("listitem").map((li) => li.textContent)).toEqual([expect.stringMatching(/^old-loginSecretDeleted just now, gone for good on /)]));
  expect(go.DeletedSecrets.mock.calls.length).toBe(lists + 1);
});

test("a vault with purge protection offers no purge, and says why", async () => {
  const user = await open("payments-prod");
  go.DeletedSecrets.mockResolvedValueOnce([{ name: "old-login", deleted: days(-3), until: days(87), protected: true }]);
  await user.click(await screen.findByRole("button", { name: "Deleted items" }));
  expect((await box().findByText(/purge protection/)).textContent).toBe("payments-prod has purge protection, so nobody can purge what is deleted here. Azure removes it for good on its day.");
  expect(box().getByRole("button", { name: "Bring old-login back" })).toBeTruthy();
  expect(box().queryByRole("button", { name: /Purge/ })).toBeNull();
});

// The purge may have left for Azure by then, and Azure can take minutes. Nobody has to wait for it in front of the dialog.
test("a purge that is on its way goes on when the deleted items are closed, and the vault says what has come of it", async () => {
  const user = await open("payments-prod");
  twice();
  for (const [way, name, left] of [
    ["Close", "old-login", ["older-login"]],
    ["Escape", "older-login", []],
  ] as const) {
    await user.click(screen.getByRole("button", { name: "Deleted items" }));
    let answer!: (yes: boolean) => void;
    go.PurgeSecret.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
    await user.click(await box().findByRole("button", { name: `Purge ${name}` }));
    const close = box().getByRole("button", { name: "Close" });
    expect([close.getAttribute("aria-disabled"), close.title], way).toEqual([null, ""]);
    await leave(user, way);
    await closed();
    expect(cancelled, way).not.toContain("PurgeSecret");
    expect(screen.queryByText(`${name} was purged. Its name is free again.`), way).toBeNull();
    const reads = go.Items.mock.calls.length;
    await act(async () => answer(true));
    expect(screen.getByText(`${name} was purged. Its name is free again.`).closest("[role=status]"), way).toBeTruthy();
    expect(screen.queryByRole("dialog"), way).toBeNull();
    expect(go.Items.mock.calls.length, way).toBe(reads); // the vault itself has not changed
    // The deleted items know it as well. Azure's list can still have it for a moment.
    await user.click(screen.getByRole("button", { name: "Deleted items" }));
    await waitFor(() => expect(box().queryByText(/Asking Azure/), way).toBeNull());
    expect(box().getByRole("status").textContent, way).toBe(`${name} was purged. Its name is free again.`);
    expect(box().queryAllByRole("listitem").map((li) => within(li).getByRole("button", { name: /^Purge/ }).getAttribute("aria-label")), way).toEqual(left.map((l) => `Purge ${l}`));
    await leave(user);
    await closed();
    go.DeletedSecrets.mockResolvedValue([{ name: "older-login", deleted: days(-80), until: null, protected: false }]); // by now Azure's list has caught up
  }
});

// One change is made at a time there, and leaving is no way around that.
test("a purge that is on its way shows when the deleted items are opened again, and nothing else is sent meanwhile", async () => {
  const user = await open("payments-prod");
  twice();
  await bin(user);
  let answer!: (yes: boolean) => void;
  go.PurgeSecret.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await leave(user);
  await closed();
  await bin(user);
  expect(box().getByRole("status").textContent).toBe("Purging old-login after your yes…");
  for (const name of ["Purge old-login", "Purge older-login", "Bring old-login back", "Bring older-login back"]) {
    expect(box().getByRole("button", { name }).getAttribute("aria-disabled"), name).toBe("true");
    await user.click(box().getByRole("button", { name }));
  }
  expect(go.PurgeSecret).toHaveBeenCalledTimes(1);
  expect(go.RecoverSecret).not.toHaveBeenCalled();
  await act(async () => answer(true));
  // It is told where the user is, and once.
  expect(screen.getAllByText("old-login was purged. Its name is free again.")).toEqual([box().getByRole("status")]);
  expect(box().getAllByRole("listitem")).toHaveLength(1);
  expect(box().getByRole("button", { name: "Purge older-login" }).getAttribute("aria-disabled")).toBe("false");
});

// Go asks before it changes anything, and does not tell the window when it has asked. The deleted items can be opened
// again minutes after the yes, while Azure is still at it. So what they say meanwhile has to be true before the yes
// and after it: nothing that the yes is still to come, and nothing that it was given.
test("what the deleted items say of a purge or a bring-back that is on its way is true before the yes and after it", async () => {
  const user = await open("payments-prod");
  for (const [name, call, says] of [
    ["Purge old-login", go.PurgeSecret, "Purging old-login after your yes…"],
    ["Bring old-login back", go.RecoverSecret, "Bringing old-login back after your yes…"],
  ] as const) {
    await bin(user);
    let answer!: (yes: boolean) => void;
    call.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
    await user.click(box().getByRole("button", { name }));
    expect(box().getByRole("status").textContent, name).toBe(says);
    await leave(user);
    await closed();
    await bin(user);
    expect(box().getByRole("status").textContent, name).toBe(says);
    await act(async () => answer(false));
    await leave(user);
    await closed();
  }
});

// What Go has to say about it is for the dialog, with what the user can do about it. The vault says that there is something.
test("what goes wrong after the deleted items were closed shows in the vault, and the deleted items say why", async () => {
  const user = await open("payments-prod");
  await bin(user);
  let answer!: (e: Error) => void;
  go.PurgeSecret.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await leave(user);
  await closed();
  await act(async () => answer(trouble(Reason.NoPolicy)));
  let line = screen.getByText("The purge of old-login went wrong. The deleted items say why.").closest("p")!;
  expect(line.closest("[role=status]")).toBeTruthy();
  expect(line.classList.contains("done")).toBe(false); // it is no good news
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  await user.click(within(line).getByRole("button", { name: "Deleted items" }));
  expect(box().getByRole("alert").textContent).toMatch(/You may not purge here.*the permission Purge/);
  await box().findByText("old-login");
  // It was about that time. The next one begins without it, and the vault does not send anybody there for it any more.
  await leave(user);
  await closed();
  expect(screen.queryByText(/The deleted items say why/)).toBeNull();
  await bin(user);
  expect(box().queryByRole("alert")).toBeNull();
  // Whatever went wrong with a bring-back, the vault is read again: the thing may be back all the same.
  go.RecoverSecret.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)));
  await user.click(box().getByRole("button", { name: "Bring older-login back" }));
  await leave(user, "Escape");
  await closed();
  const reads = go.Items.mock.calls.length;
  await act(async () => answer(trouble(Reason.NotFound)));
  line = screen.getByText("Bringing older-login back went wrong. The deleted items say why.").closest("p")!;
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
  await user.click(within(line).getByRole("button", { name: "Deleted items" }));
  expect(box().getByRole("alert").textContent).toMatch(/Somebody may have brought it back/);
  // While the dialog is there, it says such things itself, and the vault behind it has nothing to add.
  go.PurgeSecret.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(await box().findByRole("button", { name: "Purge old-login" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/You may not purge here/));
  go.RecoverSecret.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(box().getByRole("button", { name: "Bring old-login back" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/the permission Recover/));
  expect(screen.queryByText(/old-login went wrong|old-login back went wrong/)).toBeNull();
  // Closing looks at the vault after a bring-back that may have worked, and once.
  const before = go.Items.mock.calls.length;
  await leave(user);
  await closed();
  expect(go.Items.mock.calls.length).toBeGreaterThan(before);
  await bin(user);
  const after = go.Items.mock.calls.length;
  await leave(user);
  await closed();
  expect(go.Items.mock.calls.length).toBe(after);
});

// The vault has one place for what has come of the last thing that was done in it, and the next thing takes that place.
// What the deleted items have to say can come minutes later, and somebody has to look at it. So it has a line of its own.
test("what the deleted items tell the vault stays until they are opened, and takes nothing else away", async () => {
  const user = await open("payments-prod", "db-password");
  await bin(user);
  let answer!: (e: Error) => void;
  go.PurgeSecret.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await leave(user);
  await closed();
  const gone = "db-password was deleted. For a while it can be brought back.";
  const wrong = "The purge of old-login went wrong. The deleted items say why.";
  await user.click(await remove());
  expect(await screen.findByText(gone)).toBeTruthy();
  expect(screen.getByText("Purging old-login…")).toBeTruthy();
  await act(async () => answer(trouble(Reason.NoRole)));
  expect(screen.getByText(gone)).toBeTruthy();
  expect(screen.getByText(wrong)).toBeTruthy();
  // Nothing that is done next takes it away: not a letter, not another item, and not what else the vault has to say.
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "tok");
  await user.click(await screen.findByRole("row", { name: /^api-token/ }));
  expect(screen.queryByText(gone)).toBeNull();
  expect(screen.getByText(wrong)).toBeTruthy();
  await user.click(await remove());
  expect(await screen.findByText("api-token was deleted. For a while it can be brought back.")).toBeTruthy();
  expect(screen.getByText(wrong)).toBeTruthy();
  // The deleted items say it themselves, with the reason. So it goes when they are opened, and it does not come back.
  await user.click(within(screen.getByText(wrong).closest("p")!).getByRole("button", { name: "Deleted items" }));
  expect(box().getByRole("alert").textContent).toMatch(/You may not purge here/);
  expect(screen.queryByText(wrong)).toBeNull();
  expect(screen.getByText("api-token was deleted. For a while it can be brought back.")).toBeTruthy();
  await leave(user);
  await closed();
  expect(screen.queryByText(wrong)).toBeNull();
});

// That a thing is back is not so once it is deleted again, and a name is not free once something has it.
test("that a thing is back, or that its name is free again, goes with the next thing that happens to its name, and not with another thing", async () => {
  const user = await open("payments-prod", "db-password");
  /** late has Go answer a call when what it returns is called. */
  const late = (call: typeof go.RecoverSecret) => {
    let answer!: () => void;
    const real = call.getMockImplementation()!;
    call.mockImplementationOnce((...args) => new Promise((resolve) => (answer = () => resolve(real(...args)))));
    return () => act(async () => answer());
  };
  const was = (secret: string) => `${secret} was deleted. For a while it can be brought back.`;
  await user.click(await remove());
  go.DeletedSecrets.mockResolvedValue([{ name: "db-password", deleted: days(0), until: days(90), protected: false }]);
  go.DeletedKeys.mockResolvedValue([{ name: "shop", deleted: days(-1), until: days(89), protected: false }]);
  await user.click(within((await screen.findByText(was("db-password"))).closest("p")!).getByRole("button", { name: "Deleted items" }));
  let answer = late(go.RecoverSecret);
  await user.click(await box().findByRole("button", { name: "Bring db-password back" }));
  await leave(user);
  await closed();
  await answer();
  const back = "db-password is back.";
  expect(await screen.findByText(back)).toBeTruthy();
  // Another secret that is deleted leaves it, and this one takes it away.
  for (const [secret, stays] of [["api-token", true], ["db-password", false]] as const) {
    await user.click(await screen.findByRole("row", { name: new RegExp(`^${secret}`) }));
    await user.click(await remove());
    await screen.findByText(was(secret));
    expect(!!screen.queryByText(back), secret).toBe(stays);
  }
  const secret = async (called: string) => {
    await user.click(screen.getByRole("button", { name: "New secret" }));
    await user.type(box().getByLabelText("Name"), called);
    await user.type(box().getByLabelText("Value"), "x");
    await user.click(box().getByRole("button", { name: "Create" }));
    await closed();
  };
  const key = async (called: string) => {
    await user.click(screen.getByRole("button", { name: "Create something else" }));
    await user.click(screen.getByRole("menuitem", { name: "New key…" }));
    await user.type(box().getByLabelText("Name"), called);
    await user.click(box().getByRole("button", { name: "Create" }));
    await closed();
  };
  // A secret and a key of one name are two things. To Azure a name is the same one in any capitals.
  go.DeletedSecrets.mockResolvedValue([{ name: "old-login", deleted: days(-3), until: days(87), protected: false }]);
  for (const [purge, call, free, other, same] of [
    ["Purge the key shop", go.PurgeKey, "The key shop was purged. Its name is free again.", () => secret("shop"), () => key("Shop")],
    ["Purge old-login", go.PurgeSecret, "old-login was purged. Its name is free again.", () => key("old-login"), () => secret("Old-Login")],
  ] as const) {
    await user.click(screen.getByTitle("Deleted items"));
    answer = late(call);
    await user.click(await box().findByRole("button", { name: purge }));
    await leave(user);
    await closed();
    await answer();
    expect(await screen.findByText(free)).toBeTruthy();
    await other();
    expect(screen.getByText(free)).toBeTruthy();
    await same();
    expect(screen.queryByText(free)).toBeNull();
  }
});

// Azure can take minutes, and the dialog is closed by then. Without a word in the vault nobody would know that something is still going on.
test("while a purge or a bring-back is on its way and the deleted items are closed, the vault says so, and then what has come of it", async () => {
  const user = await open("payments-prod", "db-password");
  everything();
  for (const [name, call, busy, done] of [
    ["Purge old-login", go.PurgeSecret, "Purging old-login…", "old-login was purged. Its name is free again."],
    ["Purge the key old-signing", go.PurgeKey, "Purging the key old-signing…", "The key old-signing was purged. Its name is free again."],
    ["Bring old-login back", go.RecoverSecret, "Bringing old-login back…", "old-login is back."],
    ["Bring the key old-signing back", go.RecoverKey, "Bringing the key old-signing back…", "The key old-signing is back."],
    ["Bring the certificate old-site back", go.RecoverCertificate, "Bringing the certificate old-site back…", "The certificate old-site is back, with its key and its secret."],
  ] as const) {
    await bin(user);
    let answer!: (yes: boolean) => void;
    call.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
    await user.click(await box().findByRole("button", { name }));
    expect(screen.queryByText(busy), name).toBeNull(); // the dialog says it while it is there
    await leave(user);
    await closed();
    const line = screen.getByText(busy).closest("p")!;
    expect(line.closest("[role=status]"), name).toBeTruthy();
    expect(line.className, name).toBe("partly done"); // nothing is wrong
    expect(within(line).queryByRole("button"), name).toBeNull();
    // Whoever opens the deleted items again hears it there, and whoever leaves them again hears it in the vault.
    await bin(user);
    expect(screen.queryByText(busy), name).toBeNull();
    expect(box().getByRole("status").textContent, name).toBe(`${busy.slice(0, -1)} after your yes…`);
    await leave(user);
    await closed();
    expect(screen.getByText(busy), name).toBeTruthy();
    await act(async () => answer(true));
    expect(screen.queryByText(busy), name).toBeNull();
    expect(screen.getByText(done).closest("[role=status]"), name).toBeTruthy();
    expect(screen.getByText(done).closest("p")!.className, name).toBe("partly done");
    // It may have come while the user was busy with something else, so turning to another item does not take it away.
    await user.click(screen.getByRole("row", { name: /^api-token/ }));
    expect(screen.getByText(done), name).toBeTruthy();
    expect(screen.getByRole("region", { name: "api-token" }), name).toBeTruthy();
  }
});

// A no to Go's question is the end of it. Nothing was purged, and nothing is back.
test("after a no with the deleted items closed, the vault says nothing about it any more", async () => {
  const user = await open("payments-prod");
  for (const [name, call, busy] of [
    ["Purge old-login", go.PurgeSecret, "Purging old-login…"],
    ["Bring old-login back", go.RecoverSecret, "Bringing old-login back…"],
  ] as const) {
    await bin(user);
    let answer!: (yes: boolean) => void;
    call.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
    await user.click(box().getByRole("button", { name }));
    await leave(user);
    await closed();
    expect(screen.getByText(busy), name).toBeTruthy();
    const reads = go.Items.mock.calls.length;
    await act(async () => answer(false));
    expect(screen.queryByText(/old-login/), name).toBeNull();
    expect(go.Items.mock.calls.length, name).toBe(reads);
    await bin(user);
    expect(box().getByRole("status").textContent, name).toBe("");
    expect(box().getByRole("button", { name }).getAttribute("aria-disabled"), name).toBe("false");
    await leave(user);
    await closed();
  }
});

// The dialog names a key and a certificate by their kind, because a secret can have the same name. So does the vault for it.
test("what the vault says for the deleted items names the kind of a key and of a certificate", async () => {
  const user = await open("payments-prod");
  everything();
  for (const [name, call, said] of [
    ["Purge the key old-signing", go.PurgeKey, "The purge of the key old-signing went wrong. The deleted items say why."],
    ["Bring the key old-signing back", go.RecoverKey, "Bringing the key old-signing back went wrong. The deleted items say why."],
    ["Purge the certificate old-site", go.PurgeCertificate, "The purge of the certificate old-site went wrong. The deleted items say why."],
    ["Bring the certificate old-site back", go.RecoverCertificate, "Bringing the certificate old-site back went wrong. The deleted items say why."],
  ] as const) {
    await user.click(screen.getByTitle("Deleted items")); // the line before has a button of that name as well
    let answer!: (e: Error) => void;
    call.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)));
    await user.click(await box().findByRole("button", { name }));
    await leave(user);
    await closed();
    await act(async () => answer(trouble(Reason.NoRole)));
    expect(screen.getByText(said).closest("[role=status]"), name).toBeTruthy();
  }
  for (const [name, call, said] of [
    ["Purge the key old-signing", go.PurgeKey, "It is not clear whether the key old-signing was purged. The deleted items say more."],
    ["Bring the certificate old-site back", go.RecoverCertificate, "It is not clear whether the certificate old-site is back. The deleted items say more."],
  ] as const) {
    await user.click(screen.getByTitle("Deleted items")); // the line before has a button of that name as well
    let answer!: (e: Error) => void;
    call.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)));
    await user.click(await box().findByRole("button", { name }));
    await leave(user);
    await closed();
    await act(async () => answer(trouble(Reason.Unsure)));
    expect(screen.getByText(said).closest("[role=status]"), name).toBeTruthy();
  }
});

// Nobody knows then what Azure has done. It may have worked, so it is not told as a failure, and nothing is sent again.
test.each([
  ["a purge", "Purge old-login", go.PurgeSecret, "It is not clear whether old-login was purged. The deleted items say more.", /It is not clear whether that worked.*The secret may be purged/],
  ["a bring-back", "Bring old-login back", go.RecoverSecret, "It is not clear whether old-login is back. The deleted items say more.", /It is not clear whether that worked.*The secret may be back/],
] as const)("%s without a clear answer, after the deleted items were closed, is not told as one that went wrong", async (_, name, call, said, why) => {
  const user = await open("payments-prod");
  await bin(user);
  let answer!: (e: Error) => void;
  call.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)));
  await user.click(box().getByRole("button", { name }));
  await leave(user);
  await closed();
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Secret, "old-login")]; // it has got through
  await act(async () => answer(trouble(Reason.Unsure)));
  const line = screen.getByText(said).closest("p")!;
  expect(line.closest("[role=status]")).toBeTruthy();
  expect(line.classList.contains("done")).toBe(false); // nor is it good news
  expect(screen.queryByText(/went wrong/)).toBeNull();
  // The deleted items say what the user can do about it, and they do nothing by themselves.
  await user.click(within(line).getByRole("button", { name: "Deleted items" }));
  expect(box().getByRole("alert").textContent).toMatch(why);
  await leave(user);
  await closed();
  expect(screen.queryByText(/went wrong/)).toBeNull();
  expect(go.PurgeSecret.mock.calls.length + go.RecoverSecret.mock.calls.length).toBe(1);
});

// What comes back without a word of Go's, such as a crash in Go, is no answer of Go's: nobody knows how far the change has come.
test.each([
  ["a purge", "Purge old-login", go.PurgeSecret, "It is not clear whether old-login was purged. The deleted items say more.", /^It is not clear whether that worked\s*The secret may be purged/],
  ["a bring-back", "Bring old-login back", go.RecoverSecret, "It is not clear whether old-login is back. The deleted items say more.", /^It is not clear whether that worked\s*The secret may be back/],
] as const)("%s that ends without a word of Go's is one without a clear answer, in what the vault says and in the deleted items", async (_, name, call, said, why) => {
  const user = await open("payments-prod");
  await bin(user);
  let answer!: (e: Error) => void;
  call.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)));
  await user.click(box().getByRole("button", { name }));
  await leave(user);
  await closed();
  await act(async () => answer(new Error("runtime error: index out of range")));
  const line = screen.getByText(said).closest("p")!;
  expect(line.closest("[role=status]")).toBeTruthy();
  expect(screen.queryByText(/went wrong/)).toBeNull();
  await user.click(within(line).getByRole("button", { name: "Deleted items" }));
  expect(box().getByRole("alert").textContent).toMatch(why);
  expect(go.PurgeSecret.mock.calls.length + go.RecoverSecret.mock.calls.length).toBe(1);
});

// In a window the dialog covers the tabs, so only a test puts its vault behind another one. Whatever does that, nothing is given up.
test("a purge goes on while its vault is behind another one, and is not given up with its tab", async () => {
  const user = await open("payments-prod");
  twice();
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await user.click(await screen.findByRole("tab", { name: "payments-prod" }));
  await bin(user);
  let answer!: (yes: boolean) => void;
  go.PurgeSecret.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  fireEvent.click(screen.getByRole("tab", { name: "web-prod" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(cancelled).not.toContain("PurgeSecret");
  await act(async () => answer(true));
  await user.click(screen.getByRole("tab", { name: "payments-prod, not looked at yet" })); // the vault has said so behind the other one
  expect(box().getByRole("status").textContent).toBe("old-login was purged. Its name is free again.");
  await box().findByText("older-login");
  expect(box().getAllByRole("listitem")).toHaveLength(1);
  // A tab that is closed takes its vault along. What it has asked Go for goes on.
  await user.click(box().getByRole("button", { name: "Purge older-login" }));
  await leave(user);
  await user.click(screen.getByTitle(/^Close payments-prod/));
  expect(screen.queryByRole("tab", { name: "payments-prod" })).toBeNull();
  expect(cancelled).not.toContain("PurgeSecret");
  await act(async () => answer(true));
});

// As for a purge. Azure may bring it back all the same, and cutting Go off would lose what it has to say about that.
test("a bring-back goes on while its vault is behind another one, and is not given up with its tab", async () => {
  const user = await open("payments-prod");
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await user.click(await screen.findByRole("tab", { name: "payments-prod" }));
  await bin(user);
  let answer!: (yes: boolean) => void;
  go.RecoverSecret.mockImplementation(() => new Promise((resolve) => (answer = resolve)) as never);
  await user.click(box().getByRole("button", { name: "Bring old-login back" }));
  fireEvent.click(screen.getByRole("tab", { name: "web-prod" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(cancelled).not.toContain("RecoverSecret");
  await act(async () => answer(false));
  await user.click(screen.getByRole("tab", { name: "payments-prod, not looked at yet" })); // the vault has said behind the other one that it was on its way
  await user.click(box().getByRole("button", { name: "Bring older-login back" }));
  await leave(user);
  await user.click(screen.getByTitle(/^Close payments-prod/));
  expect(screen.queryByRole("tab", { name: "payments-prod" })).toBeNull();
  expect(cancelled).not.toContain("RecoverSecret");
  await act(async () => answer(true));
  expect(go.RecoverSecret).toHaveBeenCalledTimes(2);
});

// The window forgets what is on its way when its vault is closed and opened again, and Go does not. It refuses a
// second purge or bring-back of the same thing then, and the dialog says so as it says what else Go refuses.
test("what Go refuses because the thing is being purged or brought back already shows in the deleted items", async () => {
  const user = await open("payments-prod");
  await bin(user);
  let answer!: (yes: boolean) => void;
  go.PurgeSecret.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await leave(user);
  await closed();
  await user.click(screen.getByTitle(/^Close payments-prod/));
  await user.click(await screen.findByRole("button", { name: "payments-prod" }));
  await bin(user);
  // The vault that was opened anew knows nothing of the first one, so it offers everything.
  expect(box().getByRole("status").textContent).toBe("");
  expect(box().getByRole("button", { name: "Purge old-login" }).getAttribute("aria-disabled")).toBe("false");
  const refusal = trouble(Reason.Other, { message: "old-login is being purged already. Wait for what Azure says about it" });
  const said = "That did not workold-login is being purged already. Wait for what Azure says about it"; // its name is spelled as it is
  const lists = go.DeletedSecrets.mock.calls.length;
  go.PurgeSecret.mockRejectedValueOnce(refusal);
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  expect((await box().findByRole("alert")).textContent).toBe(said);
  // Nothing is called purged, and the list is read again as after every purge that was not made.
  expect(box().getByRole("status").textContent).toBe("");
  await waitFor(() => expect(go.DeletedSecrets.mock.calls.length).toBe(lists + 1));
  expect(box().getAllByRole("listitem")).toHaveLength(2);
  // A purge holds up a bring-back as well, and Go says which of the two is on its way.
  go.RecoverSecret.mockRejectedValueOnce(refusal);
  await user.click(box().getByRole("button", { name: "Bring old-login back" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe(""));
  expect(box().getByRole("alert").textContent).toBe(said);
  expect(screen.queryByText(/is back/)).toBeNull();
  // The first one goes on meanwhile, and the window has given up on nothing.
  expect(cancelled).toEqual([]);
  await act(async () => answer(true));
  expect(go.PurgeSecret).toHaveBeenCalledTimes(2);
  expect(go.RecoverSecret).toHaveBeenCalledTimes(1);
});

// What Azure keeps can have changed since, also by what was begun here and came to its end later.
test("the deleted items are read anew each time that they are opened, and say nothing about the time before", async () => {
  const user = await open("payments-prod");
  await bin(user);
  await user.click(box().getByRole("button", { name: "Purge old-login" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("old-login was purged. Its name is free again."));
  await leave(user);
  await closed();
  go.DeletedSecrets.mockImplementationOnce(() => new Promise(() => {}));
  await user.click(screen.getByRole("button", { name: "Deleted items" }));
  expect(box().getByText("Asking Azure…")).toBeTruthy();
  expect(box().queryAllByRole("listitem")).toHaveLength(0);
  expect(box().getByRole("status").textContent).toBe("");
});

// A row from the time before has buttons that work, for something that may not be there any more.
test("no kind shows what it had the time before while it is read anew", async () => {
  const user = await open("payments-prod");
  everything();
  await bin(user);
  await box().findByText("old-site");
  expect(box().getAllByRole("listitem")).toHaveLength(4);
  await leave(user);
  await closed();
  for (const call of [go.DeletedSecrets, go.DeletedKeys, go.DeletedCertificates]) call.mockImplementationOnce(() => new Promise(() => {}));
  await user.click(screen.getByRole("button", { name: "Deleted items" }));
  expect(box().getByText("Asking Azure…")).toBeTruthy();
  expect(box().queryAllByRole("listitem")).toHaveLength(0);
  expect(box().queryByRole("button", { name: /^(Purge|Bring) / })).toBeNull();
});

// everything gives the vault a deleted key and a deleted certificate as well.
const everything = () => {
  go.DeletedKeys.mockResolvedValue([{ name: "old-signing", deleted: days(-10), until: days(80), protected: false }]);
  go.DeletedCertificates.mockResolvedValue([{ name: "old-site", deleted: days(-1), until: days(89), protected: false }]);
};

test("one list has the deleted secrets, keys and certificates, the last one that was deleted first", async () => {
  const user = await open("payments-prod");
  everything();
  await bin(user);
  await box().findByText("old-site");
  const rows = box().getAllByRole("listitem").map((li) => li.textContent);
  expect(rows).toHaveLength(4);
  expect(rows[0]).toMatch(/^old-siteCertificateDeleted 1 day ago, gone for good on /);
  expect(rows[1]).toMatch(/^old-loginSecretDeleted 3 days ago, gone for good on /);
  expect(rows[2]).toMatch(/^old-signingKeyDeleted 10 days ago, gone for good on /);
  expect(rows[3]).toMatch(/^older-loginSecretDeleted 3 months ago/);
  // What Azure does with a certificate, and why its key and its secret are not here.
  expect(box().getByText(/A certificate comes back with its key and its secret/).textContent).toMatch(/takes them along when it is purged.*not in this list/);
  for (const name of ["Bring the key old-signing back", "Purge the key old-signing", "Bring the certificate old-site back", "Purge the certificate old-site", "Bring old-login back", "Purge old-login"])
    expect(box().getByRole("button", { name })).toBeTruthy();
});

// Only the time of its deletion tells a deleted thing from another one of its name, so Go purges nothing without it.
test("what Azure gives no time of deletion for can come back, and its purge is off and says why", async () => {
  go.DeletedSecrets.mockResolvedValue([
    { name: "old-login", deleted: days(-3), until: days(87), protected: false },
    { name: "undated", deleted: "0001-01-01T00:00:00Z", until: days(40), protected: false },
  ]);
  const user = await open("payments-prod");
  await bin(user);
  const row = box().getByText("undated").closest("li")!;
  expect(row.textContent).toMatch(/^undatedSecretDeleted, Azure does not say when, gone for good on /);
  expect(row.querySelector("small")!.title).toBe("");
  const purge = within(row).getByRole("button", { name: "Purge undated" });
  expect(purge.getAttribute("aria-disabled")).toBe("true");
  expect(purge.title).toBe("Azure does not say when it was deleted, and only that tells it from another one of its name.");
  await user.click(purge);
  expect(go.PurgeSecret).not.toHaveBeenCalled();
  expect(within(row).getByRole("button", { name: "Bring undated back" }).getAttribute("aria-disabled")).toBe("false");
  // The others are as they were.
  const dated = box().getByRole("button", { name: "Purge old-login" });
  expect([dated.getAttribute("aria-disabled"), dated.title]).toEqual(["false", ""]);
});

// Each kind shows when Azure has answered for it. Rows that come late should not surprise anybody.
test("while a kind is still being read, the list says that it may change", async () => {
  const user = await open("payments-prod");
  let answer!: () => void;
  go.DeletedKeys.mockImplementationOnce(() => new Promise((resolve) => (answer = () => resolve([{ name: "old-signing", deleted: days(-1), until: days(89), protected: false }]))) as never);
  await bin(user);
  expect(box().getAllByRole("listitem")).toHaveLength(2);
  expect(box().getByText("Asking Azure. This list may still change.").className).toBe("hint");
  await act(async () => answer());
  expect(box().getAllByRole("listitem")).toHaveLength(3);
  expect(box().queryByText(/Asking Azure/)).toBeNull();
});

test("a deleted key comes back and is opened, and a certificate says what comes with it", async () => {
  const user = await open("payments-prod");
  everything();
  await bin(user);
  await user.click(await box().findByRole("button", { name: "Bring the key old-signing back" }));
  await closed();
  expect(go.RecoverKey).toHaveBeenCalledExactlyOnceWith("payments-prod", "old-signing");
  expect(await screen.findByRole("region", { name: "old-signing" })).toBeTruthy();
  expect(screen.getByText("old-signing is back.").closest("[role=status]")).toBeTruthy();
  everything();
  await bin(user);
  await user.click(await box().findByRole("button", { name: "Bring the certificate old-site back" }));
  await closed();
  expect(go.RecoverCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", "old-site");
  expect(await screen.findByRole("region", { name: "old-site" })).toBeTruthy();
  expect(screen.getByText("old-site is back, with its key and its secret.").closest("[role=status]")).toBeTruthy();
  expect(go.RecoverSecret).not.toHaveBeenCalled();
});

test("a key and a certificate are purged as a secret is, and a refusal names their kind", async () => {
  const user = await open("payments-prod");
  everything();
  await bin(user);
  await user.click(await box().findByRole("button", { name: "Purge the key old-signing" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("The key old-signing was purged. Its name is free again."));
  expect(go.PurgeKey).toHaveBeenCalledExactlyOnceWith("payments-prod", "old-signing");
  await user.click(box().getByRole("button", { name: "Purge the certificate old-site" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("The certificate old-site was purged. Its name is free again."));
  expect(go.PurgeCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", "old-site");
  expect(box().getAllByRole("listitem")).toHaveLength(2);
  expect(go.PurgeSecret).not.toHaveBeenCalled();
  await user.click(box().getByRole("button", { name: "Close" }));
  await closed();

  everything();
  await bin(user);
  const lists = go.DeletedKeys.mock.calls.length;
  go.PurgeKey.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(await box().findByRole("button", { name: "Purge the key old-signing" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/You may not purge here.*Key Vault Crypto Officer/);
  go.PurgeCertificate.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(box().getByRole("button", { name: "Purge the certificate old-site" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/You may not purge here.*the permission Purge for certificates/));
  go.RecoverKey.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(box().getByRole("button", { name: "Bring the key old-signing back" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/You may not change keys here.*Key Vault Crypto Officer/));
  go.PurgeKey.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(box().getByRole("button", { name: "Purge the key old-signing" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/The key may be purged/));
  // The keys were read again after each purge of a key that failed, and for nothing else.
  await waitFor(() => expect(go.DeletedKeys.mock.calls.length).toBe(lists + 2));
});

// A secret, a key and a certificate can have the same name, and be deleted at the same moment.
test("a key is purged by itself, also when a deleted secret has its name", async () => {
  const user = await open("payments-prod");
  const shared = { name: "shared", deleted: days(-2), until: days(88), protected: false };
  go.DeletedSecrets.mockResolvedValue([shared]);
  go.DeletedKeys.mockResolvedValue([shared]);
  const complaints = vi.spyOn(console, "error");
  onTestFinished(() => complaints.mockRestore());
  await user.click(await screen.findByRole("button", { name: "Deleted items" }));
  await waitFor(() => expect(box().getAllByRole("listitem")).toHaveLength(2));
  await user.click(box().getByRole("button", { name: "Purge the key shared" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("The key shared was purged. Its name is free again."));
  expect(box().getAllByRole("listitem").map((li) => li.textContent)).toEqual([expect.stringMatching(/^sharedSecretDeleted 2 days ago/)]);
  expect(go.PurgeKey).toHaveBeenCalledExactlyOnceWith("payments-prod", "shared");
  expect(go.PurgeSecret).not.toHaveBeenCalled();
  // React says so if two rows go by the same key, and can mix them up then.
  expect(complaints).not.toHaveBeenCalled();
});

// It was about another try, and may be about another thing.
test("what went wrong before is not on screen while the next purge or bring-back is on its way", async () => {
  const user = await open("payments-prod");
  await bin(user);
  for (const [name, call] of [
    ["Purge older-login", go.PurgeSecret],
    ["Bring older-login back", go.RecoverSecret],
  ] as const) {
    go.PurgeSecret.mockRejectedValueOnce(trouble(Reason.NoPolicy));
    await user.click(box().getByRole("button", { name: "Purge old-login" }));
    expect((await box().findByRole("alert")).textContent).toMatch(/You may not purge here/);
    let answer!: () => void;
    call.mockImplementationOnce(() => new Promise((resolve) => (answer = () => resolve(false))) as never);
    await user.click(box().getByRole("button", { name }));
    expect(box().getByRole("status").textContent).toMatch(/older-login.* after your yes…$/);
    expect(box().queryByRole("alert")).toBeNull();
    await act(async () => answer());
    expect(box().getByRole("status").textContent).toBe("");
    expect(box().queryByRole("alert")).toBeNull();
  }
});

test("a bring-back without a clear answer says what kind may be back", async () => {
  const user = await open("payments-prod");
  everything();
  await bin(user);
  for (const [name, call, what] of [
    ["Bring the key old-signing back", go.RecoverKey, "key"],
    ["Bring the certificate old-site back", go.RecoverCertificate, "certificate"],
    ["Bring old-login back", go.RecoverSecret, "secret"],
  ] as const) {
    call.mockRejectedValueOnce(trouble(Reason.Unsure));
    await user.click(await box().findByRole("button", { name }));
    await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(new RegExp(`The ${what} may be back\\. Close this to see what the vault has now`)));
  }
});

test("a kind that cannot be listed says so in its place, and the others are there", async () => {
  const user = await open("payments-prod");
  go.DeletedKeys.mockRejectedValueOnce(trouble(Reason.NoRole));
  go.DeletedCertificates.mockResolvedValueOnce([{ name: "old-site", deleted: days(-1), until: days(89), protected: false }]);
  await bin(user);
  expect(await box().findByText("The deleted keys could not be listed.")).toBeTruthy();
  // The role that it names is the one for that kind.
  expect(box().getByRole("alert").textContent).toMatch(/You don't have access to this.*for the role Key Vault Reader\. /);
  expect(box().getAllByRole("listitem")).toHaveLength(3);
  expect(box().queryByText(/There are none/)).toBeNull();
  await user.click(box().getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(box().queryByText("The deleted keys could not be listed.")).toBeNull());
  expect(box().queryByRole("alert")).toBeNull();
  expect(box().getAllByRole("listitem")).toHaveLength(3);
});

test("a vault without soft delete has no list of what is deleted, and says so", async () => {
  const user = await open("payments-prod");
  for (const list of [go.DeletedSecrets, go.DeletedKeys, go.DeletedCertificates]) list.mockRejectedValueOnce(trouble(Reason.NotKept));
  await user.click(await screen.findByRole("button", { name: "Deleted items" }));
  expect((await box().findByText(/no soft delete/)).textContent).toBe("payments-prod has no soft delete, so it keeps nothing that is deleted. There is nothing to bring back or to purge.");
  expect(box().queryByRole("listitem")).toBeNull();
  expect(box().queryByRole("alert")).toBeNull();
  expect(box().queryByText(/There are none|Azure keeps them/)).toBeNull();
  // Soft delete is a setting of the vault and not of a kind, so one such answer is enough.
  await user.click(box().getByRole("button", { name: "Close" }));
  go.DeletedSecrets.mockResolvedValueOnce([]);
  go.DeletedKeys.mockRejectedValueOnce(trouble(Reason.NotKept));
  await user.click(screen.getByRole("button", { name: "Deleted items" }));
  expect(await box().findByText(/no soft delete/)).toBeTruthy();
  await later(10);
  expect(box().queryByRole("alert")).toBeNull();
  expect(box().queryByText(/could not be listed|There are none|Azure keeps them/)).toBeNull();
});

test("no deleted secrets, or none that can be listed", async () => {
  const user = await open("payments-prod");
  go.DeletedSecrets.mockResolvedValueOnce([]);
  await user.click(await screen.findByRole("button", { name: "Deleted items" }));
  expect(await box().findByText(/There are none/)).toBeTruthy();
  await user.click(box().getByRole("button", { name: "Close" }));
  go.DeletedSecrets.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(screen.getByRole("button", { name: "Deleted items" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/for the role Key Vault Secrets User, or Key Vault Reader if you only need the names\. /);
  await user.click(await box().findByRole("button", { name: "Try again" }));
  expect(await box().findByText("old-login")).toBeTruthy();
});

test("a new secret with the name of a deleted one says where that is", async () => {
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  await user.type(box().getByLabelText("Name"), "old-login");
  await user.type(box().getByLabelText("Value"), "x");
  go.SaveSecret.mockRejectedValueOnce(trouble(Reason.Deleted));
  await user.click(box().getByRole("button", { name: "Create" }));
  // Azure does not say of what kind that is: a deleted certificate keeps the name of its secret as well.
  const said = (await box().findByRole("alert")).textContent;
  expect(said).toMatch(/^Something deleted has this name.*bring it back under Deleted items\./);
  expect(said).not.toMatch(/deleted secret/i);
});
