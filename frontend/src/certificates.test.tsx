import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { Kind, Making, Reason } from "./api";
import { cancelled, contents, go, item, trouble } from "./test/go";
import { later, open, start } from "./test/setup";

type User = ReturnType<typeof start>;

const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const box = () => within(screen.getByRole("dialog"));
const closed = () => waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
const never = () => new Promise<never>(() => {});
const entry = (name: string) => within(screen.getByRole("menu")).getByRole("menuitem", { name });
const more = () => screen.findByRole("button", { name: "Create something else" });
const field = (label: string) => box().getByLabelText<HTMLInputElement>(label);
const radio = (label: string) => box().getByRole<HTMLInputElement>("radio", { name: label });
const chosen = (group: string) => within(box().getByRole("radiogroup", { name: group })).getAllByRole<HTMLInputElement>("radio").map((r) => `${r.labels![0].textContent}${r.checked ? " (chosen)" : ""}`);
const button = (name: string) => box().getByRole("button", { name });
const off = (name: string) => button(name).getAttribute("aria-disabled") === "true";
const line = () => box().getByRole("status").textContent;
const reads = () => go.Items.mock.calls.filter(([, kind]) => kind === Kind.Certificate).length;
const said = (text: string) => screen.queryByText(text)?.closest("[role=status]");

/** escape is what the key does to a dialog. It tells whether the dialog has let it. */
const escape = () => {
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  if (!fireEvent(dialog, new Event("cancel", { cancelable: true }))) return false;
  dialog.close();
  fireEvent(dialog, new Event("close"));
  return true;
};

/** begin opens the dialog for a new certificate, and types its name and whom it is for. */
const begin = async (user: User, called = "tls", whom = "www.contoso.example") => {
  await user.click(await more());
  await user.click(entry("New certificate…"));
  if (called) await user.type(field("Name"), called);
  if (whom) await user.type(field("Common name"), whom);
};

/** became has Go say once what has become of a certificate that Azure has not made, in its own words. */
const became = (outcome: Making, message: string) => go.CreateCertificate.mockResolvedValueOnce({ outcome, item: null, message });

/** unsure has Go say once that nobody knows whether Azure makes the certificate. The made-up vault has it then, or not. */
const unsure = (made: boolean, more = {}) =>
  go.CreateCertificate.mockImplementationOnce(async (vault, spec) => {
    if (made) contents[vault] = [...contents[vault], item(Kind.Certificate, spec.name)];
    throw trouble(Reason.Unsure, more);
  });

/** slowly holds the lists of a kind back until what it returns is called. */
const slowly = (kind = Kind.Certificate) => {
  const waiting: (() => void)[] = [];
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === kind) await new Promise<void>((resolve) => waiting.push(resolve));
    return real(...args);
  });
  return () => act(async () => waiting.splice(0).forEach((arrive) => arrive()));
};

/** unread has the list of certificates fail for a reason until what it returns is called. */
const unread = (reason: Reason) => {
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === Kind.Certificate) throw trouble(reason);
    return real(...args);
  });
  return () => void go.Items.mockImplementation(real);
};

const mayBe = "The certificate tls may have been created. Strongroom reads the vault again to see whether it is there.";
const notListed = "The vault was read again, and it lists no certificate called tls. Azure may still be making it: look again in a while.";

/** at is the field with a label, with all that stands at it. */
const at = (label: string) => field(label).closest(".field")!;

test("the menu beside New secret has a new certificate after a new key, and it opens its dialog", async () => {
  const user = await open("payments-prod");
  await user.click(await more());
  expect(within(screen.getByRole("menu")).getAllByRole("menuitem").map((e) => e.textContent)).toEqual(["New key…", "New certificate…"]);
  await user.click(entry("New certificate…"));
  expect(screen.getByRole("dialog", { name: "New certificate in payments-prod" })).toBeTruthy();
  await user.click(button("Cancel"));
  await closed();
  expect(go.CreateCertificate).not.toHaveBeenCalled(); // opening the dialog asks for nothing
});

test("a new certificate is asked for as it was chosen, and opened with what Go says of it", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  // What the user was looking for would hide it.
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "pass");
  await user.click(screen.getByRole("button", { name: "Secrets 3" }));
  await begin(user);
  // The browser gives the keyboard to the first thing in a dialog that can take it. The made-up browser of the tests does not.
  expect(screen.getByRole("dialog").querySelector("input, button, select, textarea, [tabindex]")).toBe(field("Name"));
  expect(box().getByText("Strongroom makes a certificate that signs itself: no certificate authority stands behind it.")).toBeTruthy();
  await user.type(field("Host names"), "www.contoso.example{Enter}*.contoso.example, pay.contoso.example  ");
  await user.clear(field("Valid for, in months"));
  await user.type(field("Valid for, in months"), "24");
  expect(chosen("Key")).toEqual(["RSA (chosen)", "Elliptic curve"]);
  expect(chosen("Key size")).toEqual(["2048 bits (chosen)", "3072 bits", "4096 bits"]);
  expect(box().queryByRole("radiogroup", { name: "Curve" })).toBeNull();
  await user.click(radio("Elliptic curve"));
  expect(chosen("Curve")).toEqual(["P-256 (chosen)", "P-384", "P-521"]);
  expect(box().queryByRole("radiogroup", { name: "Key size" })).toBeNull();
  await user.click(radio("P-384"));
  go.Items.mockImplementation(never); // it does not take the whole list to see it
  await user.click(button("Create…"));
  expect(go.CreateCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", {
    name: "tls", commonName: "www.contoso.example", names: ["www.contoso.example", "*.contoso.example", "pay.contoso.example"], months: 24, kind: "EC", size: 0, curve: "P-384",
  });
  await closed();
  expect(screen.getByRole("region", { name: "tls" })).toBeTruthy();
  expect(screen.getByRole("row", { name: /^tls/ }).getAttribute("aria-selected")).toBe("true");
  expect(rows()).toHaveLength(6);
  const news = screen.getByText("Azure has made the certificate tls.").closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly done", true]);
});

test("a new certificate is valid for 12 months, with an RSA key of 2048 bits and for no host names, unless something else is chosen", async () => {
  const user = await open("payments-prod");
  await begin(user);
  expect(field("Valid for, in months").value).toBe("12");
  await user.click(button("Create…"));
  expect(go.CreateCertificate).toHaveBeenLastCalledWith("payments-prod", { name: "tls", commonName: "www.contoso.example", names: [], months: 12, kind: "RSA", size: 2048, curve: "" });
  await closed();
  // What was chosen for the other kind is not sent along: Go refuses a key that has both.
  await begin(user, "tls-2");
  await user.click(radio("Elliptic curve"));
  await user.click(radio("P-521"));
  await user.click(radio("RSA"));
  await user.click(radio("4096 bits"));
  await user.click(button("Create…"));
  expect(go.CreateCertificate).toHaveBeenLastCalledWith("payments-prod", { name: "tls-2", commonName: "www.contoso.example", names: [], months: 12, kind: "RSA", size: 4096, curve: "" });
  await closed();
  expect(go.CreateCertificate).toHaveBeenCalledTimes(2);
});

// Go checks all of it as well, and says what to change. The dialog says what it can before anybody is asked.
test("a certificate that Go would refuse for its name, whom it is for, its months or too many host names is not asked for", async () => {
  const user = await open("payments-prod");
  await begin(user, "", "");
  const refused = async (label: string, text: string, why = "") => {
    await user.clear(field(label));
    if (text) await user.type(field(label), text);
    await user.click(button("Create…"));
    expect(field(label).matches(":invalid"), `${label}: ${text}`).toBe(true);
    expect(field(label).title, `${label}: ${text}`).toBe(why); // which the browser says at the field
    expect(go.CreateCertificate).not.toHaveBeenCalled();
  };
  const fine = async (label: string, text: string) => {
    await user.clear(field(label));
    await user.type(field(label), text);
    expect(field(label).matches(":valid"), `${label}: ${text}`).toBe(true);
  };
  await refused("Name", "", "Letters, digits and hyphens");
  await refused("Name", "tls_2", "Letters, digits and hyphens");
  await fine("Name", "tls-2");
  for (const whom of ["", "www.contoso.example, O=Contoso", "CN=www.contoso.example", "a+b", 'a"b', "a/b"]) await refused("Common name", whom, "Up to 64 letters, digits, spaces and . - _ * @ ( ) '");
  for (const whom of ["*.contoso.example", "Ada's laptop (test) @ home_2", "Bücher Müller", "x".repeat(65)]) await fine("Common name", whom);
  expect(field("Common name").value).toBe("x".repeat(64)); // the field takes no more
  for (const months of ["", "0", "121", "1.5", "-3"]) await refused("Valid for, in months", months);
  for (const months of ["1", "120"]) await fine("Valid for, in months", months);
  const hosts = (n: number) => Array.from({ length: n }, (_, i) => `h${i}.contoso.example`).join("\n");
  fireEvent.change(field("Host names"), { target: { value: hosts(11) } });
  await user.click(button("Create…"));
  expect(field("Host names").validationMessage).toBe("A certificate is for up to 10 host names.");
  expect(go.CreateCertificate).not.toHaveBeenCalled();
  fireEvent.change(field("Host names"), { target: { value: hosts(10) } });
  await user.click(button("Create…"));
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
  expect(go.CreateCertificate.mock.calls[0][1].names).toHaveLength(10);
  await closed();
});

// What the user types would end up in the system's word lists and forms.
test("nothing that is typed about a new certificate is kept, checked or changed by the system", async () => {
  const user = await open("payments-prod");
  await begin(user);
  for (const label of ["Name", "Common name", "Host names"]) expect(["autocomplete", "autocorrect", "autocapitalize", "spellcheck"].map((a) => field(label).getAttribute(a)), label).toEqual(["off", "off", "off", "false"]);
});

// One name on each line. In every other field Enter is the press of "Create…".
test("Enter in the host names makes a line, also while it is held, and asks for nothing", async () => {
  const user = await open("payments-prod");
  await begin(user);
  await user.type(field("Host names"), "www.contoso.example{Enter}{Enter}pay.contoso.example{Enter}");
  expect(field("Host names").value).toBe("www.contoso.example\n\npay.contoso.example\n");
  expect(field("Host names").tagName).toBe("TEXTAREA");
  // The window lets no held Enter through, except where it makes lines.
  expect(fireEvent.keyDown(field("Host names"), { key: "Enter", repeat: true })).toBe(true);
  expect(fireEvent.keyDown(field("Common name"), { key: "Enter", repeat: true })).toBe(false);
  expect(go.CreateCertificate).not.toHaveBeenCalled();
  await user.click(button("Create…"));
  expect(go.CreateCertificate.mock.calls[0][1].names).toEqual(["www.contoso.example", "pay.contoso.example"]);
});

test("while Go looks and asks about a certificate, the dialog waits, and a no leaves it as it was", async () => {
  let answer!: (became: null) => void;
  go.CreateCertificate.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  const user = await open("payments-prod");
  await begin(user);
  await user.type(field("Host names"), "www.contoso.example");
  await user.type(field("Common name"), "{Enter}");
  expect(line()).toBe("Asking Azure…");
  expect(document.activeElement).toBe(button("Create…")); // the keyboard does not get lost
  expect(off("Create…")).toBe(true);
  // Once is enough: a second press, two quick clicks and Enter start nothing.
  await user.click(button("Create…"));
  await user.dblClick(button("Create…"));
  await user.keyboard("{Enter}");
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
  // Nothing can be changed, and Escape does not take away what waits for the answer.
  await user.type(field("Name"), "-and-more");
  await user.type(field("Host names"), "{Enter}pay.contoso.example");
  await user.click(radio("Elliptic curve"));
  expect([field("Name").value, field("Host names").value, radio("RSA").checked]).toEqual(["tls", "www.contoso.example", true]);
  expect(escape()).toBe(false);
  expect(screen.getByRole("dialog", { name: "New certificate in payments-prod" })).toBeTruthy();
  const read = reads();
  await act(async () => answer(null)); // the user has said no
  expect(line()).toBe("");
  expect(box().queryByRole("alert")).toBeNull();
  expect(off("Create…")).toBe(false);
  expect([field("Name").value, field("Common name").value, field("Host names").value, field("Valid for, in months").value]).toEqual(["tls", "www.contoso.example", "www.contoso.example", "12"]);
  await user.type(field("Name"), "-2");
  expect(field("Name").value).toBe("tls-2");
  expect(reads()).toBe(read); // nothing has changed
  expect(screen.queryByText(/certificate tls/)).toBeNull(); // and the vault says nothing
  expect(escape()).toBe(true);
  await closed();
  expect(rows()).toHaveLength(5);
});

// A key that is held down presses again and again. After a quick no, the next of them would ask once more.
test("Enter that is held down asks for a certificate once", async () => {
  go.CreateCertificate.mockResolvedValue(null);
  const user = await open("payments-prod");
  await begin(user);
  // What a browser makes of Enter in a form: it presses the form's button, unless the page has taken the key.
  const enter = (repeat = false) => fireEvent.keyDown(document.activeElement!, { key: "Enter", repeat }) && fireEvent.click(button("Create…"));
  const answered = () => waitFor(() => expect(off("Create…")).toBe(false));
  for (const at of [field("Name"), field("Valid for, in months"), button("Create…")]) {
    go.CreateCertificate.mockClear();
    at.focus();
    enter();
    expect(off("Create…")).toBe(true);
    await answered(); // the user has said no
    for (let i = 0; i < 5; i++) enter(true);
    expect(go.CreateCertificate).toHaveBeenCalledOnce();
    enter(); // let go, and pressed anew
    expect(go.CreateCertificate).toHaveBeenCalledTimes(2);
    await answered();
  }
});

// Nothing was made, so the user can change what they have chosen and ask again. A closed dialog would have them type all of it once more.
test("a certificate that Azure could not make, or that somebody has stopped, says so in Go's words, and the dialog stays", async () => {
  const user = await open("payments-prod");
  await begin(user);
  await user.type(field("Host names"), "www.contoso.example");
  const read = reads();
  for (const [outcome, message] of [
    [Making.Failed, "Azure could not make the certificate tls. It says: The subject name is not valid"],
    [Making.Failed, "Azure could not make the certificate tls, and does not say why."],
    [Making.Cancelled, "Somebody has stopped Azure while it made the certificate tls, so it is not there."],
  ] as const) {
    became(outcome, message);
    await user.click(button("Create…"));
    const alert = await box().findByRole("alert");
    expect(alert.textContent).toBe(`That did not work${message}`);
    expect(within(alert).queryByText("Details")).toBeNull(); // it has said all of it
    expect(alert.closest(".field")).toBeNull(); // it is about no field
    expect([off("Create…"), line()]).toEqual([false, ""]);
    expect(document.activeElement).toBe(button("Create…"));
  }
  expect([field("Name").value, field("Common name").value, field("Host names").value]).toEqual(["tls", "www.contoso.example", "www.contoso.example"]);
  expect(reads()).toBe(read); // nothing has changed
  expect(screen.getAllByText(/the certificate tls/).every((said) => said.closest("dialog"))).toBe(true); // and the vault says nothing
  go.CreateCertificate.mockImplementationOnce(never);
  await user.click(button("Create…"));
  expect(box().queryByRole("alert")).toBeNull(); // that was about the last try
  expect(go.CreateCertificate).toHaveBeenCalledTimes(4);
});

// Azure has taken the request, and Go has stopped looking. Its sentence says to look again in a while, and nobody does that for the user again and again.
test("a certificate that Azure is still making, or whose making nobody has seen, closes the dialog, and the vault says so and reads its certificates once", async () => {
  const user = await open("payments-prod", "db-password");
  for (const [outcome, message] of [
    [Making.InProgress, "Azure is still making the certificate tls. Look at the certificates of payments-prod again in a while."],
    [Making.Unseen, "Azure has begun to make the certificate tls, and Strongroom could not see how that went. Look at the certificates of payments-prod again in a while."],
  ] as const) {
    await begin(user);
    const read = reads();
    go.CreateCertificate.mockClear();
    became(outcome, message);
    await user.click(button("Create…"));
    await closed();
    const news = screen.getByText(message).closest("p")!;
    expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly", true]);
    await waitFor(() => expect(reads()).toBe(read + 1));
    await later(120_000);
    expect(reads()).toBe(read + 1); // once
    expect(go.CreateCertificate).toHaveBeenCalledOnce(); // and nothing asks for it again
    // Whoever was at something else stays there: nothing is there to open.
    expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
    expect(rows()).toHaveLength(5);
  }
});

test("what Go refuses about the name or about a host name is said at that field, and the keyboard goes there", async () => {
  const user = await open("payments-prod");
  await begin(user);
  await user.type(field("Host names"), "www.contoso.example{Enter}10.0.0.7");
  for (const [problem, label, what] of [
    [trouble(Reason.Exists, { message: "payments-prod already has a certificate named tls, and Strongroom gives a certificate no new version. Choose another name" }), "Name", /^There is a certificate with this name already\s*payments-prod already has a certificate named tls, and Strongroom gives a certificate no new version\. Choose another name\.$/], // the vault is spelled as it is
    [trouble(Reason.Deleted), "Name", /^Something deleted has this name/],
    [trouble(Reason.Other, { message: '"10.0.0.7" ends in a number, as an address does. Strongroom makes a certificate for host names, such as www.example.com' }), "Host names", /^That did not work\s*"10\.0\.0\.7" ends in a number, as an address does\. Strongroom makes a certificate for host names, such as www\.example\.com$/],
    [trouble(Reason.Other, { message: '"www.contoso.example" is not a host name, such as www.example.com or *.example.com' }), "Host names", /^That did not work\s*"www\.contoso\.example" is not a host name/],
  ] as const) {
    go.CreateCertificate.mockRejectedValueOnce(problem);
    await user.click(button("Create…"));
    const alert = await box().findByRole("alert");
    expect(alert.textContent).toMatch(what);
    expect(at(label).contains(alert), label).toBe(true);
    expect(box().getAllByRole("alert")).toHaveLength(1);
    await waitFor(() => expect(document.activeElement, label).toBe(field(label)));
  }
  // What is about no field, or about one that Go does not name beyond doubt, is the dialog's own problem, above its buttons.
  for (const [problem, what] of [
    [trouble(Reason.NoRole), /^You may not change certificates here.*Key Vault Certificates Officer/],
    // Before Azure makes a certificate, Go lists the versions of the name.
    [trouble(Reason.NoPolicy), /Ask someone who manages it for the permissions List and Create for certificates\./],
    [trouble(Reason.Other, { message: "the common name says whom the certificate is for, such as a host name. It has up to 64 letters, digits, spaces and . - _ * @ ( ) '" }), /^That did not work\s*The common name says whom the certificate is for/],
    [trouble(Reason.Other, { message: '"pay.contoso.example" is a name that nobody has typed here' }), /^That did not work\s*"pay\.contoso\.example" is a name/],
    [trouble(Reason.Unreachable), /^No answer from payments-prod/],
  ] as const) {
    go.CreateCertificate.mockRejectedValueOnce(problem);
    await user.click(button("Create…"));
    const alert = await box().findByRole("alert");
    expect(alert.textContent).toMatch(what);
    expect(alert.closest(".field")).toBeNull();
    expect(box().getAllByRole("alert")).toHaveLength(1);
    expect(document.activeElement).toBe(button("Create…"));
  }
  expect([field("Name").value, field("Host names").value]).toEqual(["tls", "www.contoso.example\n10.0.0.7"]);
  expect(reads()).toBe(1); // none of these has changed anything
});

test("text from Go about a certificate is never markup", async () => {
  const evil = `<img src=x onerror="document.title='owned'"><b>bold</b>`;
  const user = await open("payments-prod");
  await begin(user);
  await user.type(field("Host names"), "www.contoso.example");
  // At a field, as the dialog's problem, as what has become of the certificate, and in the vault.
  go.CreateCertificate.mockRejectedValueOnce(trouble(Reason.Exists, { message: evil }));
  go.CreateCertificate.mockRejectedValueOnce(trouble(Reason.Other, { message: `"www.contoso.example" ${evil}` }));
  go.CreateCertificate.mockRejectedValueOnce(trouble(Reason.Other, { message: evil }));
  became(Making.Failed, evil);
  for (let i = 0; i < 4; i++) {
    await user.click(button("Create…"));
    await waitFor(() => expect(off("Create…")).toBe(false));
    expect(box().getByRole("alert").textContent).toContain(evil);
    expect(document.querySelector("img, b")).toBeNull();
  }
  became(Making.InProgress, evil);
  await user.click(button("Create…"));
  await closed();
  expect(said(evil)).toBeTruthy();
  expect(document.querySelector("img, b")).toBeNull();
  expect(document.title).not.toBe("owned");
});

// Nobody knows then whether Azure makes the certificate. Asked once more, it could not be told any more which try has made it.
test("after no clear answer the vault is read again, and the same certificate is not asked for until its list is there", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  const read = reads();
  unsure(false);
  await user.click(button("Create…"));
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toMatch(/^It is not clear whether that worked\s*The certificate may have been created\. Strongroom reads the vault again to see whether it is there\./);
  expect(alert.closest(".field")).toBeNull();
  await waitFor(() => expect(reads()).toBe(read + 1));
  expect(said(mayBe)).toBeTruthy();
  expect([off("Create…"), line()]).toEqual([true, "Reading the vault again, to see whether it has this certificate…"]);
  await user.click(button("Create…"));
  await user.type(field("Name"), "{Enter}");
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
  // A certificate of another name can be asked for. To Azure the name is the certificate, in any capitals and whatever else is chosen for it.
  await user.type(field("Name"), "-2");
  expect([off("Create…"), line()]).toEqual([false, ""]);
  await user.type(field("Name"), "{Backspace}{Backspace}");
  expect(off("Create…")).toBe(true);
  await user.type(field("Common name"), "x");
  await user.click(radio("Elliptic curve"));
  expect(off("Create…")).toBe(true);
  await user.clear(field("Name"));
  await user.type(field("Name"), "TLS");
  expect(off("Create…")).toBe(true);
  await user.click(button("Create…"));
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
  await user.clear(field("Name"));
  await user.type(field("Name"), "tls");
  // The list is there, and it has no such certificate. Azure may not be done with it. Go looks once more before anything is asked of Azure.
  await arrive();
  await waitFor(() => expect(off("Create…")).toBe(false));
  expect(box().getByRole("alert").textContent).toMatch(/^The list has no such certificate\s*The vault was read again, and it lists no certificate called tls\. Azure may still be making it: look again in a while\. You can try again: Strongroom looks first whether the name is still free\./);
  const news = screen.getAllByText(notListed).find((said) => !said.closest("dialog"))!.closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly", true]);
  expect(reads()).toBe(read + 1); // nobody reads again and again
  expect(screen.getByRole("dialog", { name: "New certificate in payments-prod" })).toBeTruthy();
  await user.click(button("Create…"));
  expect(go.CreateCertificate).toHaveBeenCalledTimes(2);
  await arrive();
  await closed();
  expect(screen.getByRole("row", { name: /^tls/ }).getAttribute("aria-selected")).toBe("true");
});

test("after no clear answer, a certificate that the list has then is shown as the one that was made", async () => {
  const user = await open("payments-prod");
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "pass"); // which would hide it
  await begin(user, "TLS");
  const arrive = slowly();
  // Azure takes a name in any capitals, and the vault lists it as it has it.
  go.CreateCertificate.mockImplementationOnce(async (vault) => {
    contents[vault] = [...contents[vault], item(Kind.Certificate, "tls")];
    throw trouble(Reason.Unsure, { intercepted: true });
  });
  await user.click(button("Create…"));
  expect((await box().findByRole("alert")).textContent).toMatch(/Something on your network answered instead of Azure\. The certificate may have been created\./);
  expect(screen.queryByRole("row", { name: /^tls/ })).toBeNull();
  await arrive();
  await closed();
  expect(screen.getByRole("region", { name: "tls" })).toBeTruthy();
  expect(screen.getByRole("row", { name: /^tls/ }).getAttribute("aria-selected")).toBe("true");
  const news = screen.getByText("The certificate tls was created.").closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly done", true]);
  expect(screen.queryByText(/lists no certificate/)).toBeNull();
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
});

// What has kept the answer away often keeps the list away as well.
test("after no clear answer, a list of certificates that cannot be read says nothing, and the dialog has the way to read it again", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const works = unread(Reason.Unreachable);
  unsure(true);
  await user.click(button("Create…"));
  await waitFor(() => expect(box().getAllByRole("alert").map((a) => a.textContent)).toEqual([expect.stringMatching(/^It is not clear whether that worked/), expect.stringMatching(/^No answer from payments-prod/)]));
  expect([off("Create…"), line()]).toEqual([true, "The vault could not be read, so nobody knows whether it has this certificate."]);
  await user.click(button("Create…"));
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
  expect(screen.queryByText(/lists no certificate/)).toBeNull();
  works();
  // The button goes away with its alert. Without a mouse, somebody would be nowhere in the dialog then.
  const arrive = slowly();
  button("Try again").focus();
  await user.keyboard("{Enter}");
  await waitFor(() => expect(box().queryByRole("button", { name: "Try again" })).toBeNull());
  expect(document.activeElement).toBe(button("Create…"));
  await arrive();
  await closed();
  expect(screen.getByRole("region", { name: "tls" })).toBeTruthy();
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
});

// Signing in again takes away what the dialog has said, and has the vault read once more.
test("after no clear answer and a new sign-in, the dialog still says what has come of the certificate", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const works = unread(Reason.OtherUser);
  unsure(false);
  await user.click(button("Create…"));
  const change = await box().findByRole("button", { name: "Continue with that account" });
  works();
  await user.click(change);
  await waitFor(() => expect(off("Create…")).toBe(false));
  expect(box().queryByRole("alert")).toBeNull();
  expect(line()).toBe(notListed);
});

// It may have been too late: Go may have sent the request by then, and Azure may be at it. The answer that comes after all is nobody's.
test("giving up while Go looks and asks has the vault read again, and that vault alone says what has come of the certificate", async () => {
  let answer!: (became: { outcome: Making; item: ReturnType<typeof item>; message: string }) => void;
  go.CreateCertificate.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  const user = await open("payments-prod");
  await begin(user);
  await user.click(button("Create…"));
  const arrive = slowly();
  const read = reads();
  await user.click(button("Cancel"));
  await closed();
  expect(cancelled).toContain("CreateCertificate");
  await waitFor(() => expect(reads()).toBe(read + 1));
  const news = screen.getByText(mayBe).closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly", true]);
  // Until the list is there, the certificate is not asked for once more.
  await begin(user);
  expect([off("Create…"), line()]).toEqual([true, "Reading the vault again, to see whether it has this certificate…"]); // this dialog has no alert that says so
  await user.click(button("Create…"));
  await user.click(button("Cancel"));
  await closed();
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
  // The user has turned to another vault when Go answers after all, and Azure has made the certificate.
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  const made = item(Kind.Certificate, "tls");
  contents["payments-prod"] = [...contents["payments-prod"], made];
  await act(async () => answer({ outcome: Making.Made, item: made, message: "Azure has made the certificate tls." }));
  await arrive();
  const web = within(screen.getByRole("tabpanel", { name: "web-prod" }));
  await waitFor(() => expect(web.getAllByRole("row")).toHaveLength(2));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText("Azure has made the certificate tls.")).toBeNull(); // nobody has waited for these words
  expect(web.queryByText(/tls/)).toBeNull();
  expect(web.queryByRole("row", { selected: true })).toBeNull();
  // The vault that was asked says it, where it is.
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  const told = screen.getByText("The certificate tls was created.").closest("p")!;
  expect([told.className, !!told.closest("[role=status]"), !!told.closest("[role=tabpanel]")!.getAttribute("aria-label")]).toEqual(["partly done", true, true]);
  expect(told.closest("[role=tabpanel]")!.getAttribute("aria-label")).toBe("payments-prod");
  expect(rows()).toContain("tls");
  expect(screen.queryByRole("row", { selected: true })).toBeNull(); // whoever has closed the dialog is at something else by now
  expect(reads()).toBe(read + 1 + 1); // the giving up has asked for one reading, and web-prod for its own list
  expect(go.CreateCertificate).toHaveBeenCalledOnce();
});

// Azure makes a certificate in the background, and lists it when it is done.
test("giving up on a certificate that the list does not have then says that Azure may still be making it", async () => {
  go.CreateCertificate.mockImplementationOnce(never);
  const user = await open("payments-prod");
  await begin(user);
  await user.click(button("Create…"));
  await user.click(button("Cancel"));
  await closed();
  const news = (await screen.findByText(notListed)).closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly", true]);
  expect(screen.queryByRole("alert")).toBeNull();
  await begin(user);
  expect([off("Create…"), line()]).toEqual([false, ""]); // what was said before this dialog is not said in it
});

// To Azure a key and a certificate of one name are two things, and each has a list of its own.
test("a key that may have been made does not keep a certificate of its name from being asked for, and each is told by its own list", async () => {
  const user = await open("payments-prod");
  const keys = slowly(Kind.Key);
  const certificates = slowly();
  await user.click(await more());
  await user.click(entry("New key…"));
  await user.type(field("Name"), "tls");
  go.CreateKey.mockImplementationOnce(async (vault) => {
    contents[vault] = [...contents[vault], item(Kind.Key, "tls")];
    throw trouble(Reason.Unsure);
  });
  await user.click(button("Create"));
  await box().findByRole("alert");
  expect(off("Create")).toBe(true);
  await user.click(button("Cancel"));
  await closed();
  await begin(user);
  expect([off("Create…"), line()]).toEqual([false, ""]);
  unsure(false);
  await user.click(button("Create…"));
  await box().findByRole("alert");
  expect(off("Create…")).toBe(true);
  await user.click(button("Cancel"));
  await closed();
  // The certificates are there first. The key waits for the keys.
  await certificates();
  expect(await screen.findByText(notListed)).toBeTruthy();
  await user.click(await more());
  await user.click(entry("New key…"));
  await user.type(field("Name"), "tls");
  expect([off("Create"), line()]).toEqual([true, "Reading the vault again, to see whether it has this key…"]);
  await user.click(button("Cancel"));
  await closed();
  await begin(user);
  expect(off("Create…")).toBe(false);
  await user.click(button("Cancel"));
  await closed();
  await keys();
  expect((await screen.findByText("The key tls was created.")).closest("[role=status]")).toBeTruthy();
  expect([go.CreateKey.mock.calls.length, go.CreateCertificate.mock.calls.length]).toEqual([1, 1]);
});

test("what goes wrong without a word of Go's is no clear answer to a new certificate", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const read = reads();
  go.CreateCertificate.mockRejectedValueOnce(new Error("runtime error: index out of range"));
  const arrive = slowly();
  await user.click(button("Create…"));
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked\s*The certificate may have been created\. Strongroom reads the vault again to see whether it is there\.\s*Details\s*runtime error: index out of range$/);
  expect(off("Create…")).toBe(true);
  await waitFor(() => expect(reads()).toBe(read + 1));
  await arrive();
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^The list has no such certificate/));
});
