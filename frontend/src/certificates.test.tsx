import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, onTestFinished, test, vi } from "vitest";
import { Kind, Making, Reason, type CertificateFile } from "./api";
import { ada, cancelled, contents, days, go, item, next, trouble } from "./test/go";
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

/** slowly holds the lists of a kind back until what it returns is called. That waits until the vault has asked for one. */
const slowly = (kind = Kind.Certificate) => {
  const waiting: (() => void)[] = [];
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === kind) await new Promise<void>((resolve) => waiting.push(resolve));
    return real(...args);
  });
  return async () => {
    await waitFor(() => expect(waiting.length).toBeGreaterThan(0)); // the vault has asked for the list by then
    await act(async () => waiting.splice(0).forEach((arrive) => arrive()));
  };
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

/** offer has Go offer once a file that is another one than the made-up Go has. */
const offer = (about: Partial<CertificateFile>) => go.ChooseCertificateFile.mockResolvedValueOnce({ file: "tls.pfx", kind: "pfx", needsPassword: true, ...about });

/** bring opens the dialog for an import and chooses the file that Go offers. It types what the certificate is to be called, and a password. */
const bring = async (user: User, called = "tls", password = "") => {
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  await user.click(button("Choose a file…"));
  await box().findByLabelText("Name");
  if (called) await user.type(field("Name"), called);
  if (password) await user.type(field("Password"), password);
};

const secret = "correct horse battery";

/** written tells whether a text is written into the page: into what it shows, into an attribute of anything, or into its title. What somebody has typed into a field is in none of these, unless the page has put it there. */
const written = (text: string) => document.documentElement.outerHTML.includes(text) || document.title.includes(text);

/**
 * holds looks through all that React keeps for the page for a text: what its components are given, what they keep
 * and what their fields hold on to. It says where it has found it. What is in a field of the page is not React's.
 */
const holds = (text: string) => {
  const found: string[] = [];
  const seen = new Set<unknown>();
  const queue: [unknown, string][] = [];
  for (const e of [document.body, ...document.querySelectorAll("*")]) for (const key of Object.keys(e)) if (key.startsWith("__react")) queue.push([(e as never)[key], `${e.tagName}.${key.slice(0, 12)}`]);
  while (queue.length && seen.size < 400_000) {
    const [at, path] = queue.pop()!;
    if (typeof at === "string") {
      if (at.includes(text)) found.push(path);
      continue;
    }
    if (!at || (typeof at !== "object" && typeof at !== "function") || seen.has(at) || at instanceof Node || at === window) continue;
    seen.add(at);
    for (const key of Object.getOwnPropertyNames(at)) {
      let value: unknown;
      try {
        value = (at as never)[key];
      } catch {
        continue;
      }
      queue.push([value, path.length > 160 ? path : `${path}.${key}`]);
    }
  }
  return found;
};

/** uncertain has Go say once that nobody knows whether Azure has the certificate of a file. The made-up vault has it then, or not. */
const uncertain = (there: boolean, how: () => Error = () => trouble(Reason.Unsure)) =>
  go.ImportCertificate.mockImplementationOnce(async (vault, called) => {
    if (there) contents[vault] = [...contents[vault], item(Kind.Certificate, called)];
    throw how();
  });

const mayBeIn = "The certificate tls may have been imported. Strongroom reads the vault again to see whether it is there.";
const notIn = "The vault was read again, and it lists no certificate called tls.";

/** file is what the dialog says of the file that is chosen: what it is called, and what it is. */
const file = () => within(box().getByRole("group", { name: "File" })).getAllByRole("paragraph").map((p) => p.textContent);

const mayBe = "The certificate tls may have been created. Strongroom reads the vault again to see whether it is there.";
const notListed = "The vault was read again, and it lists no certificate called tls. Azure may still be making it: look again in a while.";
/** theirs is what the vault says of a certificate that its list has got since, where the window has not heard whether Go has sent anything. */
const theirs = (called = "tls") => `The vault was read again. It has a certificate called ${called}. Strongroom cannot tell whether that is the one that was asked for, because somebody else may have made it since the vault was read before.`;

/** says is what the vault in view says in its lines, one after the other. */
const says = () => [...document.querySelectorAll("[role=tabpanel]:not([hidden]) [role=status] .partly")].map((p) => p.textContent);

/** at is the field with a label, with all that stands at it. */
const at = (label: string) => field(label).closest(".field")!;

test("the menu beside New secret has a new certificate and an import after a new key, and each opens its dialog", async () => {
  const user = await open("payments-prod");
  await user.click(await more());
  expect(within(screen.getByRole("menu")).getAllByRole("menuitem").map((e) => e.textContent)).toEqual(["New key…", "New certificate…", "Import certificate…"]);
  await user.click(entry("New certificate…"));
  expect(screen.getByRole("dialog", { name: "New certificate in payments-prod" })).toBeTruthy();
  await user.click(button("Cancel"));
  await closed();
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  expect(screen.getByRole("dialog", { name: "Import a certificate into payments-prod" })).toBeTruthy();
  await user.click(button("Cancel"));
  await closed();
  // Opening a dialog asks for nothing, and for no file either.
  for (const call of [go.CreateCertificate, go.ChooseCertificateFile, go.ImportCertificate]) expect(call).not.toHaveBeenCalled();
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

// A space before or after it is easy to type and to paste, and nobody sees it. Go takes none there.
test("whom a new certificate is for goes to Go without the spaces around it", async () => {
  const user = await open("payments-prod");
  await begin(user, "tls", "  Contoso web shop ");
  await user.click(button("Create…"));
  await closed();
  expect(go.CreateCertificate.mock.calls[0][1].commonName).toBe("Contoso web shop");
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
  for (const whom of ["", "   ", " ", "www.contoso.example, O=Contoso", "CN=www.contoso.example", "a+b", 'a"b', "a/b"]) await refused("Common name", whom, "Up to 64 letters, digits, spaces and . - _ * @ ( ) ', and not spaces alone");
  for (const whom of ["*.contoso.example", "Ada's laptop (test) @ home_2", "Bücher Müller", "  a ", "x".repeat(65)]) await fine("Common name", whom);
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

// A name that is pasted can have a character that nobody sees, and Go's words about it show a name that looks right.
test("a line of the host names with a character that no host name has is refused at the field, before anything is sent", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const why = (line: number) => `Line ${line} is not a host name. One has letters, digits, dots and hyphens, with *. in front at most. If it looks right, it may have a character that does not show: type it again.`;
  for (const [text, line] of [
    ["www\u200b.contoso.example", 1],
    ["www.contoso.example\n\npay.contoso.example\nhttps://www.contoso.example/", 4],
    ["a.contoso.example, b_c.contoso.example", 1],
    ["www.contoso.example\n*.*.contoso.example", 2],
    ["www.contoso.example\nb\u00fccher.example\nx y z!", 2], // the first such line
  ] as const) {
    fireEvent.change(field("Host names"), { target: { value: text } });
    await user.click(button("Create…"));
    expect(field("Host names").matches(":invalid"), text).toBe(true);
    expect(field("Host names").validationMessage, text).toBe(why(line));
  }
  expect(go.CreateCertificate).not.toHaveBeenCalled();
  // More than ten is said first: that is about all of them.
  fireEvent.change(field("Host names"), { target: { value: Array.from({ length: 11 }, () => "a_b").join("\n") } });
  expect(field("Host names").validationMessage).toBe("A certificate is for up to 10 host names.");
  // What is written as a host name is goes to Go, which checks the rest.
  for (const text of ["", " \n\n ", "www.contoso.example", "*.contoso.example\nA-b.CONTOSO.example,pay.contoso.example\n", "10.0.0.7"]) {
    fireEvent.change(field("Host names"), { target: { value: text } });
    expect(field("Host names").matches(":valid"), text).toBe(true);
  }
  await user.click(button("Create…"));
  await closed();
  expect(go.CreateCertificate.mock.calls.map(([, spec]) => spec.names)).toEqual([["10.0.0.7"]]);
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

// Azure has made it, and Go could not read it afterwards. That is no failure of the certificate, so nothing says that it did not work.
test("a certificate that Azure has made and not shown closes the dialog, and the vault says so in Go's words and reads its certificates once", async () => {
  const user = await open("payments-prod", "db-password");
  await begin(user);
  const read = reads();
  const message = "Azure has made the certificate tls, but did not show it afterwards. Look at the certificates of payments-prod once more.";
  go.CreateCertificate.mockImplementationOnce(async (vault, spec) => {
    contents[vault] = [...contents[vault], item(Kind.Certificate, spec.name)];
    return { outcome: Making.Unshown, item: null, message };
  });
  const arrive = slowly();
  await user.click(button("Create…"));
  await closed();
  const news = screen.getByText(message).closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly", true]);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText(/did not work/)).toBeNull();
  await arrive();
  await waitFor(() => expect(rows()).toContain("tls"));
  expect(says()).toEqual(["The vault lists the certificate tls now."]); // which is all that is left to say
  await later(120_000);
  expect(reads()).toBe(read + 1); // once
  expect(go.CreateCertificate).toHaveBeenCalledOnce(); // and nothing asks for it again
  // Whoever was at something else stays there.
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
});

// Go's sentence says to look again in a while. Once the list has the certificate, the vault would say something that is not so.
test("once a later reading lists a certificate that Azure was still making, the vault says that it lists it now", async () => {
  const user = await open("payments-prod", "db-password");
  const still = (name: string) => `Azure is still making the certificate ${name}. Look at the certificates of payments-prod again in a while.`;
  const listed = (name: string) => `The vault lists the certificate ${name} now.`;
  // Azure is done just after Go has stopped looking: the one reading that the vault asks for has the certificate.
  await begin(user);
  go.CreateCertificate.mockImplementationOnce(async (vault, spec) => {
    contents[vault] = [...contents[vault], item(Kind.Certificate, spec.name)];
    return { outcome: Making.InProgress, item: null, message: still(spec.name) };
  });
  const arrive = slowly();
  await user.click(button("Create…"));
  await closed();
  expect(says()).toEqual([still("tls")]);
  await arrive();
  await waitFor(() => expect(rows()).toContain("tls"));
  expect(says()).toEqual([listed("tls")]);
  const line = screen.getByText(listed("tls")).closest("p")!;
  expect([line.className, !!line.closest("[role=status]")]).toEqual(["partly done", true]);
  // Azure is done later, and the user looks again, as the sentence says. What the vault says of the first one stays.
  for (const [outcome, message] of [
    [Making.InProgress, still("tls-2")],
    [Making.Unseen, "Azure has begun to make the certificate tls-3, and Strongroom could not see how that went. Look at the certificates of payments-prod again in a while."],
  ] as const) {
    const name = message.match(/tls-\d/)![0];
    await begin(user, name);
    became(outcome, message);
    await user.click(button("Create…"));
    await closed();
    await arrive();
    await later(60_000);
    expect(says()).toContain(message);
    contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, name)];
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    await arrive();
    await waitFor(() => expect(rows()).toContain(name));
    expect(says()).not.toContain(message);
    expect(says()).toContain(listed(name));
  }
  expect(says()).toEqual([listed("tls"), listed("tls-2"), listed("tls-3")]);
  // Nothing was selected for them: whoever was at something else stays there.
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  // Only a reading from afterwards counts. The list that is there can have a certificate that somebody else has deleted since.
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "pay");
  await begin(user, "pay");
  became(Making.InProgress, still("pay"));
  await user.click(button("Create…"));
  await closed();
  expect(rows()).toContain("pay");
  expect(says()).toContain(still("pay"));
  await arrive();
  await waitFor(() => expect(rows()).not.toContain("pay"));
  expect(says()).toContain(still("pay"));
});

test("once a later reading lists a key or a certificate that the list did not have after no clear answer, the vault says that it lists it now", async () => {
  const user = await open("payments-prod");
  await begin(user);
  unsure(false);
  await user.click(button("Create…"));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^The list has no such certificate/));
  await user.click(button("Cancel"));
  await closed();
  await user.click(await more());
  await user.click(entry("New key…"));
  await user.type(field("Name"), "k1");
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(button("Create"));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^The list has no such key/));
  await user.click(button("Cancel"));
  await closed();
  const noKey = "The vault was read again, and it lists no key called k1.";
  expect(says()).toEqual([notListed, noKey]);
  // A reading that has neither changes nothing.
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await later(1000);
  expect(says()).toEqual([notListed, noKey]);
  // Azure lists the certificate in other capitals than it was asked for.
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "TLS")];
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(rows()).toContain("TLS"));
  await waitFor(() => expect(says()).toEqual(["The vault lists the certificate TLS now.", noKey]));
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Key, "k1")];
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(rows()).toContain("k1"));
  await waitFor(() => expect(says()).toEqual(["The vault lists the certificate TLS now.", "The vault lists the key k1 now."]));
});

// A line that says that the vault has a thing is true until a list says otherwise: somebody may delete the thing, and Azure may give up making it.
test("what the vault has said of a key or a certificate that it has goes when a later reading has none of that name any more", async () => {
  const user = await open("payments-prod", "db-password");
  const refresh = () => user.click(screen.getByRole("button", { name: "Refresh" }));
  // A certificate that the vault lists now, one that it had before, a key that was created, and a key that its list does not have.
  await begin(user);
  became(Making.InProgress, "Azure is still making the certificate tls. Look at the certificates of payments-prod again in a while.");
  await user.click(button("Create…"));
  await closed();
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "tls")];
  await refresh();
  const lists = "The vault lists the certificate tls now.";
  await waitFor(() => expect(says()).toEqual([lists]));
  go.ImportCertificate.mockImplementationOnce(never);
  await bring(user, "pay", secret);
  await user.click(button("Import…"));
  await user.click(button("Cancel"));
  await closed();
  const had = "The vault was read again. It has a certificate called pay, and it had one of that name before.";
  await waitFor(() => expect(says()).toEqual([lists, had]));
  const real = go.Items.getMockImplementation()!;
  const keys = slowly(Kind.Key); // so that the dialog is closed when they are there
  for (const made of [true, false]) {
    await key(user, made ? "k1" : "k2");
    go.CreateKey.mockImplementationOnce(async (vault, spec) => {
      if (made) contents[vault] = [...contents[vault], item(Kind.Key, spec.name)];
      throw trouble(Reason.Unsure);
    });
    await user.click(button("Create"));
    await box().findByRole("alert");
    await user.click(button("Cancel"));
    await closed();
    await keys();
  }
  go.Items.mockImplementation(real);
  const all = [lists, had, "The key k1 was created.", "The vault was read again, and it lists no key called k2."];
  await waitFor(() => expect(says()).toEqual(all));
  // A reading that has them all leaves every line, and so does a list that cannot be read: it says nothing.
  await refresh();
  await later(1000);
  expect(says()).toEqual(all);
  const works = unread(Reason.Unreachable);
  await refresh();
  await screen.findByText(/Certificates are missing/);
  expect(says()).toEqual(expect.arrayContaining(all));
  works();
  await refresh();
  await waitFor(() => expect(screen.queryByText(/Certificates are missing/)).toBeNull());
  expect(says()).toEqual(all);
  // Somebody deletes the certificate that Azure has made and the key.
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "tls" && i.name !== "k1");
  await refresh();
  await waitFor(() => expect(rows()).not.toContain("tls"));
  await waitFor(() => expect(rows()).not.toContain("k1"));
  expect(says()).toEqual([had, all[3]]);
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "pay");
  await refresh();
  await waitFor(() => expect(rows()).not.toContain("pay"));
  expect(says()).toEqual([all[3]]);
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
});

// Where the dialog had the name of the certificate, the vault says as news that it was made. That says that the vault has it, as those lines do.
test("the news that a certificate was made or imported goes when a later reading has no certificate of that name any more", async () => {
  const user = await open("payments-prod");
  const refresh = () => user.click(screen.getByRole("button", { name: "Refresh" }));
  for (const news of ["Azure has made the certificate tls.", "The certificate tls was imported."]) {
    if (news.startsWith("Azure")) await begin(user);
    else await bring(user, "tls", secret);
    await user.click(button(news.startsWith("Azure") ? "Create…" : "Import…"));
    await closed();
    await waitFor(() => expect(said(news)).toBeTruthy());
    // The keys are without the name all along: they say nothing about a certificate.
    await refresh();
    await later(100);
    expect([rows().includes("tls"), !!said(news)]).toEqual([true, true]);
    contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "tls"); // somebody deletes the certificate
    await refresh();
    await waitFor(() => expect(rows()).not.toContain("tls"));
    await waitFor(() => expect(screen.queryByText(news)).toBeNull());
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
  expect(reads()).toBe(2); // none of these has changed anything. The list does not have the name that Go says is taken, so it was read once more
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
  // Azure may be at it, so the alert does not invite another try as it does for a key and for an import.
  expect(box().getByRole("alert").textContent).toBe(`The list has no such certificate${notListed}Detailsazure says unsure`);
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

// While a dialog is open, a screen reader hears nothing from the rest of the window.
test("after no clear answer, what the user has typed since stays, and the dialog says what has come of the certificate until another is asked for", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  unsure(true);
  await user.click(button("Create…"));
  await box().findByRole("alert");
  await user.type(field("Name"), "-2");
  await arrive();
  await waitFor(() => expect(rows()).toContain("tls"));
  expect(field("Name").value).toBe("tls-2");
  expect(box().queryByRole("alert")).toBeNull(); // that is settled
  expect([line(), off("Create…")]).toEqual(["The certificate tls was created.", false]);
  // What the dialog has said of that certificate is not about the next one.
  go.CreateCertificate.mockResolvedValueOnce(null);
  await user.click(button("Create…"));
  await waitFor(() => expect(off("Create…")).toBe(false));
  expect(line()).toBe("");
});

// A list that could not be read is a dialog's problem where something of its kind waits for that list, and nowhere else.
test("while a key is in doubt, certificates that cannot be read are no problem of a dialog for a certificate", async () => {
  const user = await open("payments-prod");
  const keys = slowly(Kind.Key);
  const works = unread(Reason.Unreachable);
  await user.click(await more());
  await user.click(entry("New key…"));
  await user.type(field("Name"), "tls");
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(button("Create"));
  await box().findByRole("alert");
  await user.click(button("Cancel"));
  await closed();
  await screen.findByText(/^Certificates are missing\./); // they were read for the key in doubt, and could not be
  for (const opens of [() => begin(user), () => bring(user)]) {
    await opens();
    expect(box().queryByRole("alert")).toBeNull();
    expect(line()).toBe("");
    await user.click(button("Cancel"));
    await closed();
  }
  // The key still waits for its own list.
  await user.click(await more());
  await user.click(entry("New key…"));
  await user.type(field("Name"), "tls");
  expect([off("Create"), line()]).toEqual([true, "Reading the vault again, to see whether it has this key…"]);
  expect(box().queryByRole("alert")).toBeNull();
  works();
  await keys();
  await waitFor(() => expect(off("Create")).toBe(false));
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
  await waitFor(() => expect(document.activeElement).toBe(button("Create…")));
  await arrive();
  // Nobody knows how long that reading is after the try, and somebody else can have made a certificate of that name
  // by then. So the one that the list has is not told as the one that was made, and the dialog stays.
  await waitFor(() => expect([off("Create…"), line()]).toEqual([false, theirs()]));
  expect(box().queryByRole("alert")).toBeNull();
  expect(says()).toEqual([theirs()]);
  expect(screen.queryByRole("row", { selected: true })).toBeNull();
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
  await waitFor(() => expect(line()).toBe(notListed));
  expect(box().queryByRole("alert")).toBeNull();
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
  // The vault that was asked says it, where it is, and its tab says that there is something. The window has not
  // heard whether Go had sent anything when the user gave up, so it does not say whose certificate that is.
  await user.click(screen.getByRole("tab", { name: "payments-prod, not looked at yet" }));
  const told = screen.getByText(theirs()).closest("p")!;
  expect([told.className, !!told.closest("[role=status]"), !!told.closest("[role=tabpanel]")!.getAttribute("aria-label")]).toEqual(["partly", true, true]);
  expect(screen.queryByText(/was created/)).toBeNull();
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
  // The vault has a line for each: what it says of the certificate does not take the place of what it says of the key.
  const key = "The key tls may have been created. Strongroom reads the vault again to see whether it is there.";
  expect(says()).toEqual([key, mayBe]);
  // The certificates are there first. The key waits for the keys.
  await certificates();
  expect(await screen.findByText(notListed)).toBeTruthy();
  expect(says()).toEqual([key, notListed]);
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
  expect(says()).toEqual([notListed, "The key tls was created."]);
  expect([go.CreateKey.mock.calls.length, go.CreateCertificate.mock.calls.length]).toEqual([1, 1]);
});

/** whole has Azure make a certificate once as it does: with a key and a secret of its name, which are the certificate's. */
const whole = () =>
  go.CreateCertificate.mockImplementationOnce(async (vault, { name }) => {
    const made = item(Kind.Certificate, name);
    contents[vault] = [...contents[vault], made, item(Kind.Key, name, { managed: true }), item(Kind.Secret, name, { managed: true })];
    return { outcome: Making.Made, item: made, message: `Azure has made the certificate ${name}.` };
  });
/** key opens the dialog for a new key and types its name. */
const key = async (user: User, called: string) => {
  await user.click(await more());
  await user.click(entry("New key…"));
  await user.type(field("Name"), called);
};

// Azure keeps a key and a secret for each certificate, under its name. They are the certificate's, and the list shows neither as a row.
test("the key that Azure keeps for a certificate does not make the vault say that it lists a key of that name now", async () => {
  const none = "The vault was read again, and it lists no key called shop.";
  const user = await open("payments-prod");
  await key(user, "shop");
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.Unsure)); // and Azure has not made it
  await user.click(button("Create"));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^The list has no such key/));
  await user.click(button("Cancel"));
  await closed();
  expect(says()).toEqual([none]);
  await begin(user, "shop");
  whole();
  await user.click(button("Create…"));
  await closed();
  // The keys have been read since: one that somebody else has made meanwhile is there.
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Key, "other")];
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(rows()).toContain("other"));
  expect(says()).toEqual(["Azure has made the certificate shop.", none]);
  expect(rows().filter((called) => called === "shop")).toHaveLength(1); // the certificate
});

test("a key in doubt is not told as created for the key of a certificate that was made while the keys could not be read", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toContain("signing"));
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === Kind.Key) throw trouble(Reason.Throttled);
    return real(...args);
  });
  await key(user, "shop");
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.Unsure)); // and Azure has not made it
  await user.click(button("Create"));
  await box().findAllByRole("alert"); // nobody knows, and the keys cannot be read
  await user.click(button("Cancel"));
  await closed();
  await begin(user, "shop");
  whole();
  await user.click(button("Create…"));
  await closed();
  expect(says().slice(0, 2)).toEqual(["Azure has made the certificate shop.", "The key shop may have been created. Strongroom reads the vault again to see whether it is there."]); // and then that the keys are missing
  go.Items.mockImplementation(real);
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(says()).toEqual(["Azure has made the certificate shop.", "The vault was read again, and it lists no key called shop."]));
  expect(screen.queryByText(/The key shop was created/)).toBeNull();
});

test("a key is told as created under a name that only the key of a certificate had before", async () => {
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "web"), item(Kind.Key, "web", { managed: true }), item(Kind.Secret, "web", { managed: true })];
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toContain("web"));
  // Somebody deletes the certificate, and its key with it. The window has not read the vault since.
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "web");
  await key(user, "web");
  go.CreateKey.mockImplementationOnce(async (vault, spec) => {
    contents[vault] = [...contents[vault], item(Kind.Key, spec.name)];
    throw trouble(Reason.Unsure);
  });
  await user.click(button("Create"));
  await closed(); // the key is there, and the dialog has its name
  expect(said("The key web was created.")).toBeTruthy();
  expect(screen.getByRole("region", { name: "web" })).toBeTruthy();
});

// An access policy can allow the keys and not the certificates. Nobody can tell then that a key is a certificate's,
// and the list shows it as a key. What the vault says of a name is what its list shows.
test("the key of a certificate that the list shows as a key is a key of that name in what the vault says", async () => {
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "web"), item(Kind.Key, "web", { managed: true })];
  unread(Reason.NoPolicy);
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toContain("web"));
  go.CreateKey.mockImplementationOnce(never); // Go's question is open
  await key(user, "web");
  await user.click(button("Create"));
  await user.click(button("Cancel"));
  await closed();
  expect(await screen.findByText("The vault was read again. It has a key called web, and it had one of that name before.")).toBeTruthy();
  await later(100);
  expect(rows()).toContain("web");
  expect(screen.queryByText(/lists no key called web/)).toBeNull();
});

// Go has looked, and says whose the key of that name is. The list of keys has that key, so it is not behind.
test("a name that Go says the key of a certificate has does not have the vault read again", async () => {
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "web"), item(Kind.Key, "web", { managed: true })];
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toContain("web"));
  await key(user, "WEB");
  const read = go.Items.mock.calls.length;
  for (let tries = 0; tries < 3; tries++) {
    go.CreateKey.mockRejectedValueOnce(trouble(Reason.Exists, { message: "payments-prod already has a key named WEB, which belongs to a certificate" }));
    await user.click(button("Create"));
    expect((await box().findByRole("alert")).textContent).toMatch(/which belongs to a certificate/);
    await later(100);
  }
  expect(go.Items.mock.calls.length).toBe(read);
});

// What the vault has said of a thing is not true of one that is gone.
test("a deletion takes away what the vault has said of the key or the certificate that is deleted, and nothing that it has said of another", async () => {
  for (const [kind, called, label, gone] of [
    [Kind.Certificate, "pay", "Delete certificate", /^The certificate pay was deleted, with its key and its secret\. For a while it can be brought back\./],
    [Kind.Key, "signing", "Delete key", /^The key signing was deleted\. For a while it can be brought back\./],
  ] as const) {
    const user = await open("payments-prod", called);
    const had = `The vault was read again. It has a ${kind} called ${called}, and it had one of that name before.`;
    const other = `The vault was read again, and it lists no ${kind === Kind.Key ? Kind.Certificate : Kind.Key} called ${called}.`;
    // Somebody gives up on a key and on a certificate under that name. The vault has one of the two.
    go.CreateKey.mockImplementationOnce(never);
    await key(user, called);
    await user.click(button("Create"));
    await user.click(button("Cancel"));
    await closed();
    go.ImportCertificate.mockImplementationOnce(never);
    await bring(user, called, secret);
    await user.click(button("Import…"));
    await user.click(button("Cancel"));
    await closed();
    await waitFor(() => expect(says().sort()).toEqual([had, other].sort()));
    await user.click(within(screen.getByRole("region", { name: called })).getByRole("button", { name: label }));
    await waitFor(() => expect(rows()).not.toContain(called));
    expect(says()).toEqual([expect.stringMatching(gone), other]);
    cleanup();
  }
});

// The line goes with the deletion itself, and waits for no list: what has kept an answer away can keep the list away as well.
test("a deletion takes away what the vault has said of the thing at once, in whichever capitals it was asked for, also where no list can be read after it", async () => {
  const user = await open("payments-prod", "signing");
  go.CreateKey.mockImplementationOnce(never);
  await key(user, "SIGNING");
  await user.click(button("Create"));
  await user.click(button("Cancel"));
  await closed();
  await waitFor(() => expect(says()).toEqual(["The vault was read again. It has a key called signing, and it had one of that name before."]));
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === Kind.Key) throw trouble(Reason.Unreachable);
    return real(...args);
  });
  await user.click(within(screen.getByRole("region", { name: "signing" })).getByRole("button", { name: "Delete key" }));
  await screen.findByText(/^Keys are missing\./);
  expect(says()).toEqual([expect.stringMatching(/^The key signing was deleted\. For a while it can be brought back\./), expect.stringMatching(/^Keys are missing\./)]);
});

// Escape is pressed for much: to close a dialog or a menu, and once more when nothing seems to happen. What it takes
// away from the vault is what somebody has done with. That a change may have been made, is still being made, or that
// nobody can tell what has come of it, is not that: it goes when it is not true any more, or when the user turns to something.
test("Escape leaves what the vault says of a change that may have been made, is still being made, or of which nobody can tell what has come", async () => {
  const user = await open("payments-prod", "signing");
  let fail!: () => void;
  go.DeleteKey.mockImplementationOnce(() => new Promise((_, reject) => (fail = () => reject(trouble(Reason.Unsure)))));
  await user.click(within(screen.getByRole("region", { name: "signing" })).getByRole("button", { name: "Delete key" }));
  await user.keyboard("{Escape}"); // nothing is selected now
  const search = screen.getByRole<HTMLInputElement>("searchbox", { name: "Find in payments-prod" });
  await user.type(search, "o");
  // A key that the list does not have: that is all there is to say of it.
  go.CreateKey.mockImplementationOnce(never);
  await key(user, "k1");
  await user.click(button("Create"));
  await user.click(button("Cancel"));
  await closed();
  // A certificate that Azure is still making, one that it may still be making, and one that may be somebody else's.
  await begin(user);
  const still = "Azure is still making the certificate tls. Look at the certificates of payments-prod again in a while.";
  became(Making.InProgress, still);
  await user.click(button("Create…"));
  await closed();
  go.CreateCertificate.mockImplementationOnce(never);
  await begin(user, "web");
  await user.click(button("Create…"));
  await user.click(button("Cancel"));
  await closed();
  go.ImportCertificate.mockImplementationOnce(never);
  await bring(user, "shop", secret);
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "shop")];
  await user.click(button("Import…"));
  await user.click(button("Cancel"));
  await closed();
  const none = "The vault was read again, and it lists no key called k1.";
  const making = "The vault was read again, and it lists no certificate called web. Azure may still be making it: look again in a while.";
  await waitFor(() => expect(says().sort()).toEqual([none, still, making, theirs("shop")].sort()));
  // A key that may have been made, whose list does not come, and a deletion that may have worked.
  slowly(Kind.Key);
  await key(user, "k2");
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(button("Create"));
  await box().findAllByRole("alert");
  await user.click(button("Cancel"));
  await closed();
  await act(async () => fail());
  const may = "The key k2 may have been created. Strongroom reads the vault again to see whether it is there.";
  const unclear = "It is not clear whether the key signing was deleted: it may be gone. Its details say more.";
  await waitFor(() => expect(says().sort()).toEqual([none, still, making, theirs("shop"), may, unclear].sort()));
  await later(500);
  await user.keyboard("{Escape}");
  expect(says().sort()).toEqual([still, making, theirs("shop"), may, unclear].sort());
  expect(search.value).toBe("o");
  // They do not keep the next press from what was typed into the search.
  await user.keyboard("{Escape}");
  expect([says().length, search.value]).toEqual([5, ""]);
  // Whoever turns to something in the vault has them in front of them, and has done with them.
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  expect(says()).toEqual([]);
});

// Go has looked for the thing, and says that it is not there. That is as clear as a list without it, and no list may come.
test("what Go says is not there any more takes away what the vault has said that it has, also while no list can be read, and nothing else", async () => {
  const gone = "The key signing is not there any more. Somebody may have deleted it.";
  const real = go.Items.getMockImplementation()!;
  const before = contents["payments-prod"];
  const remove = async (user: User) => {
    go.DeleteKey.mockRejectedValueOnce(trouble(Reason.NotFound));
    await user.click(within(screen.getByRole("region", { name: "signing" })).getByRole("button", { name: "Delete key" }));
    await screen.findByText(gone);
    await later(100);
  };
  // Somebody gives up on a key and on a certificate under that name. The vault has the key, and then both.
  let user = await open("payments-prod", "signing");
  const had = "The vault was read again. It has a key called signing, and it had one of that name before.";
  go.CreateKey.mockImplementationOnce(never);
  await key(user, "signing");
  await user.click(button("Create"));
  await user.click(button("Cancel"));
  await closed();
  go.ImportCertificate.mockImplementationOnce(never);
  await bring(user, "signing", secret);
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "signing")];
  await user.click(button("Import…"));
  await user.click(button("Cancel"));
  await closed();
  await waitFor(() => expect(says().sort()).toEqual([had, theirs("signing")].sort()));
  go.Items.mockRejectedValue(trouble(Reason.Throttled));
  await remove(user);
  expect(says()).toEqual([gone, theirs("signing")]); // the certificate of that name is another thing
  cleanup();
  // That the key may have been made is not what the vault has: it stays until a list tells, and none comes.
  go.Items.mockImplementation(real);
  contents["payments-prod"] = before;
  user = await open("payments-prod", "signing");
  await key(user, "signing");
  slowly(Kind.Key);
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(button("Create"));
  await box().findAllByRole("alert");
  await user.click(button("Cancel"));
  await closed();
  const may = "The key signing may have been created. Strongroom reads the vault again to see whether it is there.";
  await waitFor(() => expect(says()).toEqual([may]));
  await remove(user);
  expect(says()).toEqual([gone, may]);
});

// Each list is there when it is there, and what the vault has said of one kind is not over when the other one is told.
test("the vault says what has come of a key and of a certificate that were both in doubt, whichever list is there first", async () => {
  const user = await open("payments-prod");
  const keys = slowly(Kind.Key);
  const certificates = slowly();
  await user.click(await more());
  await user.click(entry("New key…"));
  await user.type(field("Name"), "k1");
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(button("Create"));
  await box().findByRole("alert");
  await user.click(button("Cancel"));
  await closed();
  await begin(user, "c1");
  unsure(false);
  await user.click(button("Create…"));
  await box().findByRole("alert");
  await user.click(button("Cancel"));
  await closed();
  const key = "The key k1 may have been created. Strongroom reads the vault again to see whether it is there.";
  expect(says()).toEqual([key, "The certificate c1 may have been created. Strongroom reads the vault again to see whether it is there."]);
  await certificates();
  const none = "The vault was read again, and it lists no certificate called c1. Azure may still be making it: look again in a while.";
  await waitFor(() => expect(says()).toEqual([key, none]));
  await keys();
  await waitFor(() => expect(says()).toEqual([none, "The vault was read again, and it lists no key called k1."]));
  // What else the vault says takes neither away, and a dialog that is opened and closed does not either.
  await user.click(screen.getByRole("button", { name: "Open a terminal for this vault" }));
  await waitFor(() => expect(says()).toHaveLength(3));
  await begin(user);
  await user.click(button("Cancel"));
  await closed();
  expect(says().slice(1)).toEqual([none, "The vault was read again, and it lists no key called k1."]);
  // Whoever turns to something in the vault has had them in front of them.
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  expect(says()).toEqual([]);
});

// The dialog says "Asking Azure…" then, and closes with the second one: nobody has heard of the first.
test("what has come of a certificate in doubt is still said after another one was imported while its list arrived", async () => {
  const user = await open("payments-prod");
  await bring(user, "first", secret);
  const arrive = slowly();
  uncertain(false);
  await user.click(button("Import…"));
  await box().findByRole("alert");
  await user.click(button("Choose a file…"));
  await user.clear(await box().findByLabelText("Name"));
  await user.type(field("Name"), "second");
  await user.type(field("Password"), secret);
  let answer!: (imported: ReturnType<typeof item>) => void;
  go.ImportCertificate.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await user.click(button("Import…"));
  await arrive(); // the list has no "first"
  expect(line()).toBe("Asking Azure…");
  const made = item(Kind.Certificate, "second");
  contents["payments-prod"] = [...contents["payments-prod"], made];
  await act(async () => answer(made));
  await closed();
  await arrive();
  await waitFor(() => expect(rows()).toContain("second"));
  expect(says()).toEqual(["The certificate second was imported.", "The vault was read again, and it lists no certificate called first."]);
  expect(go.ImportCertificate).toHaveBeenCalledTimes(2);
});

// One line for each thing: what the vault says of it last takes the place of what it has said before.
test("the vault says one thing about a certificate at a time", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  unsure(false);
  await user.click(button("Create…"));
  await box().findByRole("alert");
  expect(says()).toEqual([mayBe]);
  await arrive();
  await waitFor(() => expect(says()).toEqual([notListed]));
  // Asked for once more, it is made, and the dialog closes with it.
  await user.click(button("Create…"));
  await closed();
  expect(says()).toEqual(["Azure has made the certificate tls."]);
  await arrive();
  await waitFor(() => expect(rows()).toContain("tls"));
  expect(says()).toEqual(["Azure has made the certificate tls."]);
});

// What Go says of a certificate after that is the last word about it. The line has said what was known before.
test("what Go says clearly of a certificate takes away what the vault has said of it before, and a name that is taken has the vault read again", async () => {
  const still = "Azure is still making the certificate tls. Look at the certificates of payments-prod again in a while.";
  const taken = () => trouble(Reason.Exists, { message: "payments-prod already has a certificate named tls, and Strongroom gives a certificate no new version. Choose another name" });
  const user = await open("payments-prod");
  for (const [answer, more] of [
    [() => became(Making.Cancelled, "Somebody has stopped Azure while it made the certificate tls, so it is not there."), 0],
    [() => became(Making.Failed, "Azure could not make the certificate tls. It says: the policy does not allow it"), 0],
    [() => go.CreateCertificate.mockRejectedValueOnce(trouble(Reason.Deleted, { message: "a deleted certificate has the name tls. Purge it or bring it back" })), 0],
    // Go has looked, and the vault has one of that name by now: the list in the window is behind.
    [
      () =>
        go.CreateCertificate.mockImplementationOnce(async (vault) => {
          contents[vault] = [...contents[vault], item(Kind.Certificate, "tls")];
          throw taken();
        }),
      1,
    ],
  ] as const) {
    await begin(user);
    became(Making.InProgress, still);
    await user.click(button("Create…"));
    await closed();
    expect(says()).toEqual([still]);
    await begin(user);
    const read = reads();
    answer();
    await user.click(button("Create…"));
    await box().findByRole("alert");
    expect(says()).toEqual([]);
    await user.click(button("Cancel"));
    await closed();
    await later(100);
    expect([says(), reads() - read]).toEqual([[], more]);
  }
  // The list has it now, so the same answer asks for no other reading.
  expect(rows()).toContain("tls");
  await begin(user);
  const read = reads();
  go.CreateCertificate.mockRejectedValueOnce(taken());
  await user.click(button("Create…"));
  await box().findByRole("alert");
  await later(100);
  expect(reads()).toBe(read);
});

// The same holds for an import, of which the vault says that its list has no such certificate.
test("a name that Go says is taken takes away the line that says that the list has no such certificate, and has the vault read again", async () => {
  const user = await open("payments-prod");
  uncertain(false);
  await bring(user, "tls", secret);
  await user.click(button("Import…"));
  await waitFor(() => expect(says()).toEqual([notIn]));
  await user.click(button("Choose a file…"));
  await box().findByLabelText("Name");
  await user.type(field("Password"), secret);
  const read = reads();
  go.ImportCertificate.mockImplementationOnce(async (vault) => {
    contents[vault] = [...contents[vault], item(Kind.Certificate, "tls")];
    throw trouble(Reason.Exists, { message: "payments-prod already has a certificate named tls, and Strongroom gives a certificate no new version. Choose another name" });
  });
  await user.click(button("Import…"));
  await box().findByRole("alert");
  expect(says()).toEqual([]);
  await waitFor(() => expect(rows()).toContain("tls"));
  expect(reads()).toBe(read + 1);
  expect(says()).toEqual([]);
});

// Go's word is about one thing. A key and a certificate of one name are two, and to Azure a name is the same one in any capitals.
test("what Go says clearly of a thing takes away the line of that thing alone, in whichever capitals it is asked for", async () => {
  const user = await open("payments-prod");
  const none = (called: string) => `The vault was read again, and it lists no key called ${called}.`;
  const making = "The vault was read again, and it lists no certificate called shop. Azure may still be making it: look again in a while.";
  for (const called of ["shop", "till"]) {
    go.CreateKey.mockImplementationOnce(never);
    await key(user, called);
    await user.click(button("Create"));
    await user.click(button("Cancel"));
    await closed();
  }
  go.CreateCertificate.mockImplementationOnce(never);
  await begin(user, "shop");
  await user.click(button("Create…"));
  await user.click(button("Cancel"));
  await closed();
  await waitFor(() => expect(says()).toEqual([none("shop"), none("till"), making]));
  await key(user, "SHOP");
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.Exists, { message: "payments-prod already has a key named SHOP. Open that key to give it a new version" }));
  await user.click(button("Create"));
  await box().findByRole("alert");
  await later(100);
  expect(says()).toEqual([none("till"), making]);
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

// ---- A certificate from a file ----

test("an import begins with nothing chosen, and then says which file it has and asks what it needs", async () => {
  const user = await open("payments-prod");
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  expect(box().getByText("Choose a file that holds a certificate with its private key: a PFX file, which can end in .pfx or .p12, or a PEM file. Strongroom asks you before it sends anything to Azure.")).toBeTruthy();
  expect(box().getAllByRole("button").map((b) => b.textContent)).toEqual(["Cancel", "Choose a file…"]);
  expect(box().queryAllByRole("textbox")).toHaveLength(0);
  expect(box().queryByRole("group", { name: "File" })).toBeNull();
  // The one thing to do here has the keyboard.
  expect(document.activeElement).toBe(button("Choose a file…"));
  expect(go.ChooseCertificateFile).not.toHaveBeenCalled();
  await user.keyboard("{Enter}");
  expect(go.ChooseCertificateFile).toHaveBeenCalledExactlyOnceWith("payments-prod"); // the page names the vault, and no file
  await box().findByRole("group", { name: "File" });
  expect(file()).toEqual(["tls.pfx", "A PFX file that opens with a password."]);
  expect(box().getAllByRole("button").map((b) => b.textContent)).toEqual(["Choose another file…", "Cancel", "Import…"]);
  expect([field("Name").value, field("Password").value]).toEqual(["", ""]);
  expect(document.getElementById(field("Name").getAttribute("aria-describedby")!)!.textContent).toBe("What the certificate is called in the vault.");
  expect(document.getElementById(field("Password").getAttribute("aria-describedby")!)!.textContent).toBe("It opens the file. It goes to Azure with the file, and Strongroom does not keep it.");
  expect(document.activeElement).toBe(field("Name")); // the button that was pressed is gone
  expect(box().queryByText(/^Choose a file that holds/)).toBeNull();
  expect(go.ImportCertificate).not.toHaveBeenCalled();
});

test("the dialog says what kind of file was chosen, asks for a password only where the file needs one, and does not make up a name", async () => {
  const user = await open("payments-prod");
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  for (const [about, says, password] of [
    [{ file: "tls.pem", kind: "pem", needsPassword: false }, ["tls.pem", "A PEM file."], false],
    [{ file: "open.p12", needsPassword: false }, ["open.p12", "A PFX file that opens without a password."], false],
    [{ file: "" }, ["The file that you have chosen", "Its name cannot be shown here. A PFX file that opens with a password."], true],
    [{ file: "", kind: "pem", needsPassword: false }, ["The file that you have chosen", "Its name cannot be shown here. A PEM file."], false],
  ] as const) {
    offer(about);
    await user.click(box().getByRole("button", { name: /^Choose a(nother)? file…$/ }));
    await waitFor(() => expect(file()).toEqual(says));
    expect(!!box().queryByLabelText("Password")).toBe(password);
    expect(field("Name").value).toBe("");
  }
});

// Whoever made the file has chosen its name. Go sends none with a character that nobody sees, and the page counts on nothing.
test("the name of a file is text and never markup, on one line of which a long one is cut", async () => {
  const evil = `<img src=x onerror="document.title='owned'"><b>bold</b>\n\n\n${"long ".repeat(50)}.pfx`;
  offer({ file: evil });
  const user = await open("payments-prod");
  await bring(user, "");
  const name = box().getByText((_, e) => e?.textContent === evil && e.tagName === "BDI");
  expect(document.querySelector("dialog img, dialog b")).toBeNull();
  expect(document.title).not.toBe("owned");
  expect(name.title).toBe(evil); // all of it, for whoever points at it
  // These tests lay nothing out. A test at the root reads what the style sheet tells the browser about a name in this class.
  expect(name.parentElement!.className).toBe("file");
});

// The keyboard stays on the button that was pressed, so a screen reader hears nothing of the file that the dialog shows now, nor that the password is gone.
test("the dialog says which file has taken the place of the one before, and that the field for its password is empty", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  expect(line()).toBe(""); // the first choice takes the keyboard to the name
  offer({ file: "other.pfx" });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(line()).toBe("The file is other.pfx now, and the field for its password is empty."));
  expect(written(secret)).toBe(false);
  await user.type(field("Password"), secret);
  offer({ file: "site.pem", kind: "pem", needsPassword: false });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(line()).toBe("The file is site.pem now, and it needs no password."));
  expect(written(secret)).toBe(false);
  // A name that cannot be shown is not made up here either, and one that reads like markup is text.
  offer({ file: "" });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(line()).toBe("Another file is chosen now, and the field for its password is empty."));
  const evil = `<img src=x onerror="document.title='owned'"><b>bold</b>.pfx`;
  offer({ file: evil });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(line()).toBe(`The file is ${evil} now, and the field for its password is empty.`));
  expect(box().getByRole("status").querySelector("bdi")!.textContent).toBe(evil); // whichever way its letters run
  expect(document.querySelector("dialog img, dialog b")).toBeNull();
  expect(document.title).not.toBe("owned");
  // Whoever made the file has chosen its name, which can have 255 characters. The line has the beginning of a long one, and the dialog shows all of it above.
  const long = `${"\u{1F512}".repeat(40)}${"x".repeat(60)}.pfx`;
  offer({ file: long });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(line()).toBe(`The file is ${"\u{1F512}".repeat(40)}${"x".repeat(20)}… now, and the field for its password is empty.`));
  expect(file()[0]).toBe(long);
  // Whoever chooses none has the file from before, and nothing new to hear. The line is over when the import is asked for.
  go.ChooseCertificateFile.mockResolvedValueOnce(null);
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(off("Choose another file…")).toBe(false));
  expect(line()).toBe("");
  offer({ file: "other.pfx" });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(line()).toMatch(/^The file is other\.pfx now/));
  await user.type(field("Password"), secret);
  go.ImportCertificate.mockResolvedValueOnce(null); // a no to the question
  await user.click(button("Import…"));
  await waitFor(() => expect(off("Import…")).toBe(false));
  expect(line()).toBe("");
});

// A screen reader reads a field with what is tied to it. The alert alone does not say which field it is about.
// The line beside the buttons is where the dialog says why Import does nothing. What has become of the file is said there too.
test("while a certificate is in doubt, the dialog says why Import does nothing also after what it says of another file", async () => {
  const user = await open("payments-prod");
  await begin(user);
  unsure(false);
  const arrive = slowly();
  await user.click(button("Create…"));
  await box().findByRole("alert");
  await user.click(button("Cancel"));
  await closed();
  await bring(user, "tls", secret);
  const why = "Reading the vault again, to see whether it has this certificate…";
  expect([off("Import…"), line()]).toEqual([true, why]);
  offer({ file: "other.pfx", needsPassword: false });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(line()).toBe(`The file is other.pfx now, and it needs no password. ${why}`));
  expect(off("Import…")).toBe(true);
  await user.click(button("Import…"));
  expect(go.ImportCertificate).not.toHaveBeenCalled();
  // Once the list is there, the line says what has come of the certificate, after what it says of the file.
  await arrive();
  await waitFor(() => expect(line()).toBe(`The file is other.pfx now, and it needs no password. ${notListed}`));
  expect(off("Import…")).toBe(false);
});

test("what is wrong at a field is tied to that field, which is marked as wrong, in both dialogs for a certificate", async () => {
  const about = (label: string) => (field(label).getAttribute("aria-describedby") ?? "").split(" ").filter(Boolean).map((id) => document.getElementById(id)!.textContent);
  const marked = () => [...screen.getByRole("dialog").querySelectorAll("[aria-invalid]")].map((e) => [(e as HTMLInputElement).labels![0].textContent, e.getAttribute("aria-invalid")]);
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const hint = "It opens the file. It goes to Azure with the file, and Strongroom does not keep it.";
  expect([marked(), about("Password")]).toEqual([[], [hint]]);
  go.ImportCertificate.mockRejectedValueOnce(trouble(Reason.WrongPassword, { message: "the password does not open the file" }));
  await user.click(button("Import…"));
  let alert = await box().findByRole("alert");
  expect(marked()).toEqual([["Password", "true"]]);
  expect(about("Password")).toEqual([alert.textContent, hint]);
  expect(alert.textContent).toBe("That did not workThe password does not open the file");
  go.ImportCertificate.mockRejectedValueOnce(trouble(Reason.Exists, { message: "payments-prod already has a certificate named tls. Choose another name" }));
  await user.click(button("Import…"));
  await waitFor(() => expect(marked()).toEqual([["Name", "true"]]));
  alert = box().getByRole("alert");
  expect(about("Name")).toEqual([alert.textContent, "What the certificate is called in the vault."]);
  expect(about("Password")).toEqual([hint]);
  expect(field("Password").value).toBe(secret); // marking a field does not touch what is in it
  expect(written(secret)).toBe(false);
  // What is about no field marks none.
  go.ImportCertificate.mockRejectedValueOnce(trouble(Reason.Unreachable));
  await user.click(button("Import…"));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^No answer from payments-prod/));
  expect([marked(), about("Name")]).toEqual([[], ["What the certificate is called in the vault."]]);
  await user.click(button("Cancel"));
  await closed();
  // A new certificate.
  await begin(user);
  await user.type(field("Host names"), "10.0.0.7");
  const hosts = "One on each line, up to 10, such as www.example.com or *.example.com. You can leave this empty.";
  expect([marked(), about("Name"), about("Host names")]).toEqual([[], [], [hosts]]);
  go.CreateCertificate.mockRejectedValueOnce(trouble(Reason.Other, { message: '"10.0.0.7" ends in a number, as an address does. Strongroom makes a certificate for host names, such as www.example.com' }));
  await user.click(button("Create…"));
  alert = await box().findByRole("alert");
  expect(marked()).toEqual([["Host names", "true"]]);
  expect(about("Host names")).toEqual([alert.textContent, hosts]);
  go.CreateCertificate.mockRejectedValueOnce(trouble(Reason.Deleted));
  await user.click(button("Create…"));
  await waitFor(() => expect(marked()).toEqual([["Name", "true"]]));
  expect(about("Name")).toEqual([box().getByRole("alert").textContent]);
  expect(about("Host names")).toEqual([hosts]);
});

test("whoever chooses no file leaves the dialog as it was", async () => {
  go.ChooseCertificateFile.mockResolvedValueOnce(null);
  const user = await open("payments-prod");
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  await user.click(button("Choose a file…"));
  await waitFor(() => expect(off("Choose a file…")).toBe(false));
  expect(box().queryByRole("group", { name: "File" })).toBeNull();
  expect(box().queryByRole("alert")).toBeNull();
  expect(line()).toBe("");
  // Go keeps the file that it has, so the page does, with what was typed for it.
  await user.click(button("Choose a file…"));
  await user.type(await box().findByLabelText("Name"), "tls");
  await user.type(field("Password"), "correct horse");
  go.ChooseCertificateFile.mockResolvedValueOnce(null);
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(off("Choose another file…")).toBe(false));
  expect(file()).toEqual(["tls.pfx", "A PFX file that opens with a password."]);
  expect([field("Name").value, field("Password").value]).toEqual(["tls", "correct horse"]);
  expect(box().queryByRole("alert")).toBeNull();
  expect(go.ChooseCertificateFile).toHaveBeenCalledTimes(3);
});

// A file that Strongroom cannot use takes the place of the one before as well, so Go may keep none then.
test("a choice that goes wrong says why in Go's words, and no file is chosen then", async () => {
  const user = await open("payments-prod");
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  for (const message of ["Strongroom cannot read the file as a PFX file with a certificate and its private key, nor as PEM", "the file cannot be read: permission denied"]) {
    go.ChooseCertificateFile.mockRejectedValueOnce(trouble(Reason.Other, { message }));
    await user.click(box().getByRole("button", { name: /^Choose a(nother)? file…$/ }));
    const alert = await box().findByRole("alert");
    expect(alert.textContent).toBe(`That did not work${message.replace(/^t/, "T")}`);
    expect(box().queryByRole("group", { name: "File" })).toBeNull();
    expect(box().queryAllByRole("textbox")).toHaveLength(0);
    expect(document.activeElement).toBe(button("Choose a file…"));
    // The next choice takes the alert away, and the password of the file before is not that of this one.
    await user.click(button("Choose a file…"));
    await user.type(await box().findByLabelText("Name"), "{Control>}a{/Control}tls");
    expect(box().queryByRole("alert")).toBeNull();
    expect(field("Password").value).toBe("");
    await user.type(field("Password"), "correct horse");
  }
  expect(reads()).toBe(1); // none of this is about the vault
  expect(go.ImportCertificate).not.toHaveBeenCalled();
});

// Go opens no dialog for a file within a second of the last one, nor while a question is open. Nobody has chosen anything then, and Go keeps what it has.
test("a file dialog that Go does not open leaves the file, the name and the password as they were, and says why in Go's words", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  for (const message of ["Strongroom has asked for a file a moment ago. Try again in a second", "there is another question to answer first"]) {
    go.ChooseCertificateFile.mockRejectedValueOnce(trouble(Reason.NotNow, { message }));
    await user.click(button("Choose another file…"));
    const alert = await box().findByRole("alert");
    expect(alert.textContent).toBe(`That did not work${message.replace(/^t/, "T")}`);
    expect(alert.closest(".field")).toBeNull();
    expect(file()).toEqual(["tls.pfx", "A PFX file that opens with a password."]);
    expect([field("Name").value, field("Password").value]).toEqual(["tls", secret]);
    expect(document.activeElement).toBe(button("Choose another file…"));
    expect(written(secret)).toBe(false);
  }
  // The file is still the one that is imported, with the password that was typed once.
  await user.click(button("Import…"));
  await closed();
  expect(go.ImportCertificate.mock.calls).toEqual([["payments-prod", "tls", secret]]);
  // Before any file is chosen, the dialog stays as it is as well.
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  go.ChooseCertificateFile.mockRejectedValueOnce(trouble(Reason.NotNow, { message: "there is another question to answer first" }));
  await user.click(button("Choose a file…"));
  expect((await box().findByRole("alert")).textContent).toBe("That did not workThere is another question to answer first");
  expect(box().getAllByRole("button").map((b) => b.textContent)).toEqual(["Cancel", "Choose a file…"]);
});

test("another file takes the place of the first, and the password of the first goes with it", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", "correct horse");
  offer({ file: "other.pfx" });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(file()).toEqual(["other.pfx", "A PFX file that opens with a password."]));
  expect([field("Name").value, field("Password").value]).toEqual(["tls", ""]); // the name is the certificate's, whichever file it comes from
  expect(document.activeElement).toBe(button("Choose another file…"));
  await user.type(field("Password"), "battery staple");
  offer({ file: "tls.pem", kind: "pem", needsPassword: false });
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(file()).toEqual(["tls.pem", "A PEM file."]));
  expect(box().queryByLabelText("Password")).toBeNull();
  // And it is not the password of the next file either.
  await user.click(button("Choose another file…"));
  await waitFor(() => expect(file()[0]).toBe("tls.pfx"));
  expect(field("Password").value).toBe("");
  expect(go.ImportCertificate).not.toHaveBeenCalled();
});

test("while the user chooses a file, the dialog waits and asks for no second one", async () => {
  let answer!: (chosen: CertificateFile | null) => void;
  go.ChooseCertificateFile.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  const user = await open("payments-prod");
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  await user.keyboard("{Enter}");
  expect([off("Choose a file…"), line()]).toEqual([true, "Waiting for you to choose a file…"]);
  expect(document.activeElement).toBe(button("Choose a file…"));
  await user.click(button("Choose a file…"));
  await user.dblClick(button("Choose a file…"));
  await user.keyboard("{Enter}");
  expect(go.ChooseCertificateFile).toHaveBeenCalledOnce();
  expect(escape()).toBe(false); // nor does Escape take away what waits for the answer
  await act(async () => answer({ file: "tls.pfx", kind: "pfx", needsPassword: true }));
  await user.type(field("Name"), "tls");
  await user.type(field("Password"), "correct horse");
  // With a file chosen it is the same, and nothing is sent to Azure meanwhile.
  await user.click(button("Choose another file…"));
  expect([off("Choose another file…"), off("Import…"), line()]).toEqual([true, true, "Waiting for you to choose a file…"]);
  await user.click(button("Choose another file…"));
  await user.click(button("Import…"));
  await user.type(field("Name"), "{Enter}");
  expect([go.ChooseCertificateFile.mock.calls.length, go.ImportCertificate.mock.calls.length]).toEqual([2, 0]);
  expect(field("Name").value).toBe("tls"); // nothing can be changed
  // Giving up on a choice changes nothing in the vault, so nothing is said or read for it.
  const read = reads();
  await user.click(button("Cancel"));
  await closed();
  expect(cancelled).toContain("ChooseCertificateFile");
  await later(100);
  expect(reads()).toBe(read);
  expect(screen.queryByText(/may have been/)).toBeNull();
});

test("the certificate of a file is imported under the name that was typed, with the password of the file, and opened", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  // What the user was looking for would hide it.
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "pass");
  await user.click(screen.getByRole("button", { name: "Secrets 3" }));
  await bring(user, "tls", secret);
  go.Items.mockImplementation(never); // it does not take the whole list to see it
  await user.click(button("Import…"));
  expect(go.ImportCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", "tls", secret);
  await closed();
  expect(screen.getByRole("region", { name: "tls" })).toBeTruthy();
  expect(screen.getByRole("row", { name: /^tls/ }).getAttribute("aria-selected")).toBe("true");
  expect(rows()).toHaveLength(6);
  const news = screen.getByText("The certificate tls was imported.").closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly done", true]);
  expect(go.ChooseCertificateFile).toHaveBeenCalledOnce();
});

test("the certificate of a file that needs no password is imported without one", async () => {
  offer({ file: "tls.pem", kind: "pem", needsPassword: false });
  const user = await open("payments-prod");
  await bring(user, "tls");
  // A word about a password has no field to be said at here, so it is the dialog's.
  go.ImportCertificate.mockRejectedValueOnce(trouble(Reason.WrongPassword, { message: "the file needs its password" }));
  await user.keyboard("{Enter}");
  expect((await box().findByRole("alert")).textContent).toBe("That did not workThe file needs its password");
  expect(document.activeElement).toBe(button("Import…"));
  await user.keyboard("{Enter}");
  expect(go.ImportCertificate.mock.calls).toEqual([["payments-prod", "tls", ""], ["payments-prod", "tls", ""]]);
  await closed();
  expect(said("The certificate tls was imported.")).toBeTruthy();
});

// Go checks the name as well, and a file that needs a password does not open without one.
test("an import with a name that Key Vault does not take, or without the password that the file needs, is not asked for", async () => {
  const user = await open("payments-prod");
  await bring(user, "");
  await user.click(button("Import…"));
  await user.type(field("Name"), "tls_2");
  await user.click(button("Import…"));
  expect([field("Name").matches(":invalid"), field("Name").title]).toEqual([true, "Letters, digits and hyphens"]);
  await user.clear(field("Name"));
  await user.type(field("Name"), "tls-2");
  await user.click(button("Import…"));
  expect(field("Password").matches(":invalid")).toBe(true);
  expect(go.ImportCertificate).not.toHaveBeenCalled();
  // What the user types would end up in the system's word lists and forms.
  expect(["autocomplete", "autocorrect", "autocapitalize", "spellcheck"].map((a) => field("Name").getAttribute(a))).toEqual(["off", "off", "off", "false"]);
});

// It opens a private key. The page has it in the field where it is typed and hands it to Go with the import.
test("the password of a file is typed into a password field, goes to Go with the import and is nowhere else", async () => {
  const consoles = (["log", "info", "warn", "error", "debug", "trace"] as const).map((say) => vi.spyOn(console, say));
  onTestFinished(() => consoles.forEach((said) => said.mockRestore()));
  let answer!: (imported: ReturnType<typeof item>) => void;
  go.ImportCertificate.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const password = field("Password");
  expect(["type", "autocomplete", "autocorrect", "autocapitalize", "spellcheck"].map((a) => password.getAttribute(a))).toEqual(["password", "off", "off", "off", "false"]);
  expect(password.value).toBe(secret);
  expect(written(secret)).toBe(false); // the field has it, and no attribute of the field
  await user.click(button("Import…"));
  expect(go.ImportCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", "tls", secret);
  expect(written(secret)).toBe(false); // nor while Go asks
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "tls")];
  await act(async () => answer(item(Kind.Certificate, "tls")));
  await closed();
  await screen.findByRole("region", { name: "tls" });
  // It is gone with the dialog: no title, no line of the vault, no attribute and no store has it, and nothing was written about it.
  expect(document.documentElement.outerHTML).not.toContain(secret);
  expect(document.title).not.toContain(secret);
  for (const store of [localStorage, sessionStorage]) expect(JSON.stringify(Object.entries(store))).not.toContain(secret);
  for (const said of consoles) expect(JSON.stringify(said.mock.calls)).not.toContain(secret);
  // And Go has heard it once, with the import.
  for (const [call, heard] of Object.entries(go)) expect(JSON.stringify(heard.mock.calls).split(secret).length - 1, call).toBe(call === "ImportCertificate" ? 1 : 0);
});

// What React keeps of a field, it writes into the page sooner or later, and whatever reads the page's memory finds it there long after the dialog.
test("React keeps no copy of the password of a file: not while it is typed, sent or refused, and not after the file is gone", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  expect(holds("tls.pfx").length).toBeGreaterThan(0); // the search finds what React does keep
  expect(holds(secret)).toEqual([]);
  go.ImportCertificate.mockRejectedValueOnce(trouble(Reason.WrongPassword, { message: "the password does not open the file" }));
  await user.click(button("Import…"));
  await box().findByRole("alert");
  expect(field("Password").value).toBe(secret);
  expect(holds(secret)).toEqual([]);
  go.ImportCertificate.mockImplementationOnce(never);
  await user.click(button("Import…"));
  expect(go.ImportCertificate).toHaveBeenLastCalledWith("payments-prod", "tls", secret);
  expect(holds(secret)).toEqual([]); // nor while Go asks
  await user.click(button("Cancel"));
  await closed();
  expect(holds(secret)).toEqual([]);
});

// A form that the browser sends puts what is in its fields into an address or into a request of the browser's own.
test("the browser does not send the form of an import, and nothing in it has a name to be sent under", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const form = screen.getByRole("dialog").querySelector("form")!;
  expect(["action", "method", "target"].map((a) => form.getAttribute(a))).toEqual([null, null, null]);
  expect(form.querySelectorAll("[name]")).toHaveLength(0);
  go.ImportCertificate.mockResolvedValueOnce(null); // a no to the question, so the dialog stays
  const address = location.href;
  let left = true;
  await act(async () => void (left = fireEvent.submit(form)));
  expect(left).toBe(false); // the page has taken it, and the browser does nothing more
  expect(go.ImportCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", "tls", secret);
  expect(location.href).toBe(address);
  expect(field("Password").value).toBe(secret);
});

test("a password that does not open the file is said at the password, which is selected, and the file stays chosen", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", "wrong horse");
  for (const message of [
    "the password does not open the file",
    "the file needs its password",
    "the password has a character, such as an emoji, that Strongroom cannot open a file with. If it is the right password, the file needs another one before Strongroom can import it",
  ]) {
    go.ImportCertificate.mockRejectedValueOnce(trouble(Reason.WrongPassword, { message }));
    await user.click(button("Import…"));
    const alert = await box().findByRole("alert");
    expect(alert.textContent).toBe(`That did not work${message.replace(/^t/, "T")}`); // Go's sentence, and all of it
    expect(at("Password").contains(alert)).toBe(true);
    expect(box().getAllByRole("alert")).toHaveLength(1);
    await waitFor(() => expect(document.activeElement).toBe(field("Password")));
    expect([field("Password").selectionStart, field("Password").selectionEnd]).toEqual([0, "wrong horse".length]);
    expect(file()).toEqual(["tls.pfx", "A PFX file that opens with a password."]);
    expect(field("Name").value).toBe("tls");
    expect(written("wrong horse")).toBe(false); // what is said about it does not repeat it
  }
  // What is typed now takes the place of what was wrong, and Go still has the file.
  await user.keyboard(secret);
  expect(field("Password").value).toBe(secret);
  // What was wrong with the last try is not said about this one, also if the user says no to it.
  go.ImportCertificate.mockResolvedValueOnce(null);
  await user.keyboard("{Enter}");
  expect(box().queryByRole("alert")).toBeNull();
  await waitFor(() => expect(off("Import…")).toBe(false));
  expect(box().queryByRole("alert")).toBeNull();
  await user.click(button("Import…"));
  expect(go.ImportCertificate).toHaveBeenLastCalledWith("payments-prod", "tls", secret);
  await closed();
  expect(go.ChooseCertificateFile).toHaveBeenCalledOnce();
  expect(said("The certificate tls was imported.")).toBeTruthy();
});

// Go keeps a file for the session that it was chosen in, and signing in again is a new session, also of the same account.
test("after a new sign-in the dialog goes back to nothing chosen and says that the file has to be chosen again, and the password goes", async () => {
  const user = await open("payments-prod");
  const other = () => trouble(Reason.OtherUser, { message: "the Azure CLI is signed in as somebody else" });
  // Where no file was chosen, there is none to choose again.
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  expect(line()).toBe("");
  go.ChooseCertificateFile.mockRejectedValueOnce(other());
  await user.click(button("Choose a file…"));
  await user.click(await box().findByRole("button", { name: "Continue with that account" }));
  await waitFor(() => expect(box().queryByRole("alert")).toBeNull());
  expect(line()).toBe("");
  await user.click(button("Choose a file…"));
  await box().findByLabelText("Name");
  await user.type(field("Name"), "tls");
  await user.type(field("Password"), secret);
  expect(line()).toBe("");
  go.ImportCertificate.mockRejectedValueOnce(other());
  await user.click(button("Import…"));
  await user.click(await box().findByRole("button", { name: "Continue with that account" }));
  await waitFor(() => expect(box().queryByRole("group", { name: "File" })).toBeNull());
  expect(line()).toBe("Strongroom does not keep a file when you sign in again. Choose the file again.");
  expect(box().queryByRole("alert")).toBeNull();
  expect(box().getAllByRole("button").map((b) => b.textContent)).toEqual(["Cancel", "Choose a file…"]);
  expect(box().queryByLabelText("Password")).toBeNull();
  expect(written(secret)).toBe(false);
  await waitFor(() => expect(document.activeElement).toBe(button("Choose a file…")));
  // The file is chosen again, and its password typed again. What the certificate is to be called is still there.
  await user.keyboard("{Enter}");
  await box().findByLabelText("Name");
  expect([field("Name").value, field("Password").value, line()]).toEqual(["tls", "", ""]);
  await user.type(field("Password"), secret);
  await user.click(button("Import…"));
  await closed();
  expect(go.ImportCertificate).toHaveBeenCalledTimes(2);
  expect(go.ImportCertificate).toHaveBeenLastCalledWith("payments-prod", "tls", secret);
});

// Go keeps a file for a few minutes after it was last used, and one at a time.
test("an import whose file Strongroom does not keep any more goes back to nothing chosen, in Go's words, and the password goes", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const message = "Strongroom has no file for payments-prod any more. Choose the file again";
  go.ImportCertificate.mockRejectedValueOnce(trouble(Reason.NoFile, { message }));
  await user.click(button("Import…"));
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toBe(`That did not work${message}`);
  expect(alert.closest(".field")).toBeNull();
  expect(box().queryByRole("group", { name: "File" })).toBeNull();
  expect(box().getAllByRole("button").map((b) => b.textContent)).toEqual(["Cancel", "Choose a file…"]);
  expect(box().queryByLabelText("Password")).toBeNull();
  expect(document.documentElement.outerHTML).not.toContain(secret);
  expect(document.activeElement).toBe(button("Choose a file…")); // the button that was pressed is gone
  expect(reads()).toBe(1); // nothing was sent
  // The file is chosen again, and its password typed again. What the certificate is to be called is still there.
  await user.keyboard("{Enter}");
  await box().findByLabelText("Name");
  expect([field("Name").value, field("Password").value]).toEqual(["tls", ""]);
  expect(box().queryByRole("alert")).toBeNull();
  await user.type(field("Password"), secret);
  await user.click(button("Import…"));
  await closed();
  expect(go.ImportCertificate).toHaveBeenCalledTimes(2);
  expect(go.ImportCertificate).toHaveBeenLastCalledWith("payments-prod", "tls", secret);
});

test("a no to the import leaves the file, the name and the password as they were", async () => {
  go.ImportCertificate.mockResolvedValueOnce(null);
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const read = reads();
  await user.click(button("Import…"));
  await waitFor(() => expect(off("Import…")).toBe(false));
  expect(file()).toEqual(["tls.pfx", "A PFX file that opens with a password."]);
  expect([field("Name").value, field("Password").value, line()]).toEqual(["tls", secret, ""]);
  expect(box().queryByRole("alert")).toBeNull();
  expect(reads()).toBe(read); // nothing has changed
  expect(screen.queryByText(/certificate tls/)).toBeNull(); // and the vault says nothing
  // Whoever says yes the next time is asked about the same.
  await user.click(button("Import…"));
  await closed();
  expect(go.ImportCertificate.mock.calls).toEqual([["payments-prod", "tls", secret], ["payments-prod", "tls", secret]]);
  expect(go.ChooseCertificateFile).toHaveBeenCalledOnce();
});

test("what is refused about an import is said at the name where it is about the name, and is the dialog's own problem otherwise", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  for (const [problem, what] of [
    [trouble(Reason.Exists, { message: "payments-prod already has a certificate named tls, and Strongroom gives a certificate no new version. Choose another name" }), /^There is a certificate with this name already\s*payments-prod already has a certificate named tls, and Strongroom gives a certificate no new version\. Choose another name\.$/],
    [trouble(Reason.Deleted), /^Something deleted has this name/],
  ] as const) {
    go.ImportCertificate.mockRejectedValueOnce(problem);
    await user.click(button("Import…"));
    const alert = await box().findByRole("alert");
    expect(alert.textContent).toMatch(what);
    expect(at("Name").contains(alert)).toBe(true);
    await waitFor(() => expect(document.activeElement).toBe(field("Name")));
  }
  for (const [problem, what] of [
    [trouble(Reason.NoRole), /^You may not change certificates here.*Key Vault Certificates Officer/],
    // Before it sends a certificate, Go lists the versions of the name.
    [trouble(Reason.NoPolicy), /Ask someone who manages it for the permissions List and Import for certificates\./],
    [trouble(Reason.Other, { message: "The certificate in the file has ended" }), /^That did not work\s*The certificate in the file has ended$/],
    [trouble(Reason.Unreachable), /^No answer from payments-prod/],
  ] as const) {
    go.ImportCertificate.mockRejectedValueOnce(problem);
    await user.click(button("Import…"));
    const alert = await box().findByRole("alert");
    expect(alert.textContent).toMatch(what);
    expect(alert.closest(".field")).toBeNull();
    expect(document.activeElement).toBe(button("Import…"));
  }
  // The file stays after each of these, with what was typed for it.
  expect(file()[0]).toBe("tls.pfx");
  expect([field("Name").value, field("Password").value]).toEqual(["tls", secret]);
  expect(box().getAllByRole("alert")).toHaveLength(1);
  expect(written(secret)).toBe(false);
  expect(reads()).toBe(2); // none of these has changed anything. The list does not have the name that Go says is taken, so it was read once more
  expect(go.ChooseCertificateFile).toHaveBeenCalledOnce();
});

test("text from Go about a file and its import is never markup", async () => {
  const evil = `<img src=x onerror="document.title='owned'"><b>bold</b>`;
  const user = await open("payments-prod");
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  go.ChooseCertificateFile.mockRejectedValueOnce(trouble(Reason.Other, { message: evil }));
  await user.click(button("Choose a file…"));
  expect((await box().findByRole("alert")).textContent).toContain(evil);
  await user.click(button("Choose a file…"));
  await user.type(await box().findByLabelText("Name"), "tls");
  await user.type(field("Password"), secret);
  // At the password, at the name, and as the dialog's problem.
  for (const reason of [Reason.WrongPassword, Reason.Exists, Reason.Other, Reason.NoFile]) {
    go.ImportCertificate.mockRejectedValueOnce(trouble(reason, { message: evil }));
    await user.click(button("Import…"));
    expect((await box().findByRole("alert")).textContent).toContain(evil);
    expect(document.querySelector("img, b")).toBeNull();
  }
  expect(document.title).not.toBe("owned");
});

test("while Go opens the file and asks about the import, the dialog waits and starts nothing else", async () => {
  let answer!: (imported: null) => void;
  go.ImportCertificate.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  await user.keyboard("{Enter}");
  expect([off("Import…"), off("Choose another file…"), line()]).toEqual([true, true, "Asking Azure…"]);
  expect(document.activeElement).toBe(button("Import…")); // the keyboard does not get lost
  // Once is enough: a second press, two quick clicks and Enter start nothing, and no other file is asked for.
  await user.click(button("Import…"));
  await user.dblClick(button("Import…"));
  await user.keyboard("{Enter}");
  await user.click(button("Choose another file…"));
  expect([go.ImportCertificate.mock.calls.length, go.ChooseCertificateFile.mock.calls.length]).toEqual([1, 1]);
  // Nothing can be changed, and Escape does not take away what waits for the answer.
  await user.type(field("Name"), "-2");
  await user.type(field("Password"), "x");
  expect([field("Name").value, field("Password").value]).toEqual(["tls", secret]);
  expect(escape()).toBe(false);
  await act(async () => answer(null)); // the user has said no
  expect([off("Import…"), off("Choose another file…"), line()]).toEqual([false, false, ""]);
  expect(escape()).toBe(true);
  await closed();
});

// A key that is held down presses again and again. After a quick no, the next of them would ask once more.
test("Enter that is held down asks for a file once, and for an import once", async () => {
  go.ChooseCertificateFile.mockResolvedValueOnce(null).mockResolvedValueOnce(null);
  go.ImportCertificate.mockResolvedValue(null);
  const user = await open("payments-prod");
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  // What a browser makes of Enter: it presses the button that has the keyboard, or the button of the form, unless the page has taken the key.
  const enter = (press: string, repeat = false) => fireEvent.keyDown(document.activeElement!, { key: "Enter", repeat }) && fireEvent.click(button(press));
  const answered = (press: string) => waitFor(() => expect(off(press)).toBe(false));
  enter("Choose a file…");
  expect(off("Choose a file…")).toBe(true);
  await answered("Choose a file…"); // nobody has chosen one
  for (let i = 0; i < 5; i++) enter("Choose a file…", true);
  expect(go.ChooseCertificateFile).toHaveBeenCalledOnce();
  enter("Choose a file…"); // let go, and pressed anew
  expect(go.ChooseCertificateFile).toHaveBeenCalledTimes(2);
  await answered("Choose a file…");
  await user.click(button("Choose a file…"));
  await user.type(await box().findByLabelText("Name"), "tls");
  await user.type(field("Password"), secret);
  for (const from of [field("Name"), field("Password"), button("Import…")]) {
    go.ImportCertificate.mockClear();
    from.focus();
    enter("Import…");
    expect(off("Import…")).toBe(true);
    await answered("Import…"); // the user has said no
    for (let i = 0; i < 5; i++) enter("Import…", true);
    expect(go.ImportCertificate).toHaveBeenCalledOnce();
    enter("Import…");
    expect(go.ImportCertificate).toHaveBeenCalledTimes(2);
    await answered("Import…");
  }
});

// Nobody knows then whether Azure has the certificate. Go keeps no file that Azure may have, and the page sends nothing again by itself.
test("after no clear answer the certificate may have been imported: the vault is read again, and the dialog keeps neither the file nor its password", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const arrive = slowly();
  const read = reads();
  uncertain(false);
  await user.click(button("Import…"));
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toMatch(/^It is not clear whether that worked\s*The certificate may have been imported\. Strongroom reads the vault again to see whether it is there\./);
  expect(alert.closest(".field")).toBeNull();
  await waitFor(() => expect(reads()).toBe(read + 1));
  const news = screen.getByText(mayBeIn).closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly", true]);
  expect(box().queryByRole("group", { name: "File" })).toBeNull();
  expect(box().queryByLabelText("Password")).toBeNull();
  expect(document.documentElement.outerHTML).not.toContain(secret);
  expect(document.activeElement).toBe(button("Choose a file…")); // the button that was pressed is gone
  expect(line()).toBe("Reading the vault again, to see whether it has this certificate…");
  // The list is there, and it has no such certificate. Nothing is still on its way, as with one that Azure makes.
  await arrive();
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^The list has no such certificate\s*The vault was read again, and it lists no certificate called tls\. You can try again: Strongroom looks first whether the name is still free\./));
  const told = screen.getAllByText(notIn).find((said) => !said.closest("dialog"))!.closest("p")!;
  expect([told.className, !!told.closest("[role=status]")]).toEqual(["partly", true]);
  expect(screen.queryByText(/still be making/)).toBeNull();
  expect(reads()).toBe(read + 1); // nobody reads again and again
  expect(go.ImportCertificate).toHaveBeenCalledOnce(); // and nothing was sent again
  // Whoever wants to try again chooses the file again and types its password again. The name is still there.
  await user.click(button("Choose a file…"));
  await box().findByLabelText("Name");
  expect([field("Name").value, field("Password").value, off("Import…")]).toEqual(["tls", "", false]);
  await user.type(field("Password"), "wrong horse");
  // What the vault has said about the last try is not what is wrong with this one.
  go.ImportCertificate.mockRejectedValueOnce(trouble(Reason.WrongPassword, { message: "the password does not open the file" }));
  await user.click(button("Import…"));
  await waitFor(() => expect(box().getByRole("alert").textContent).toBe("That did not workThe password does not open the file"));
  await waitFor(() => expect(document.activeElement).toBe(field("Password")));
  await user.keyboard(secret);
  await user.click(button("Import…"));
  expect(go.ImportCertificate).toHaveBeenLastCalledWith("payments-prod", "tls", secret);
  expect(go.ImportCertificate).toHaveBeenCalledTimes(3);
  await arrive();
  await closed();
  expect(screen.getByRole("row", { name: /^tls/ }).getAttribute("aria-selected")).toBe("true");
});

test("after no clear answer, a certificate that the list has then is shown as the one that was imported, and until then none of its name is asked for", async () => {
  const user = await open("payments-prod");
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "pass"); // which would hide it
  await bring(user, "tls", secret);
  const arrive = slowly();
  uncertain(true);
  await user.click(button("Import…"));
  await box().findByRole("alert");
  // Whoever chooses the file again meanwhile is not asked about a certificate of that name, in any capitals.
  await user.click(button("Choose a file…"));
  await box().findByLabelText("Name");
  await user.type(field("Password"), secret);
  expect([field("Name").value, off("Import…"), line()]).toEqual(["tls", true, "Reading the vault again, to see whether it has this certificate…"]);
  await user.click(button("Import…"));
  await user.type(field("Password"), "{Enter}");
  await user.type(field("Name"), "-2");
  expect([off("Import…"), line()]).toEqual([false, ""]);
  await user.clear(field("Name"));
  await user.type(field("Name"), "TLS");
  expect(off("Import…")).toBe(true);
  expect(go.ImportCertificate).toHaveBeenCalledOnce();
  expect(screen.queryByRole("row", { name: /^tls/ })).toBeNull();
  await arrive();
  await closed();
  expect(screen.getByRole("region", { name: "tls" })).toBeTruthy();
  expect(screen.getByRole("row", { name: /^tls/ }).getAttribute("aria-selected")).toBe("true");
  const news = screen.getByText("The certificate tls was imported.").closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly done", true]);
  expect(go.ImportCertificate).toHaveBeenCalledOnce();
  expect(document.documentElement.outerHTML).not.toContain(secret);
});

// What has kept the answer away often keeps the list away as well.
test("after no clear answer to an import, a list that cannot be read says nothing, and the dialog has the way to read it again", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const works = unread(Reason.Unreachable);
  uncertain(true);
  await user.click(button("Import…"));
  await waitFor(() => expect(box().getAllByRole("alert").map((a) => a.textContent)).toEqual([expect.stringMatching(/^It is not clear whether that worked/), expect.stringMatching(/^No answer from payments-prod/)]));
  expect(line()).toBe("The vault could not be read, so nobody knows whether it has this certificate.");
  expect(screen.queryByText(/lists no certificate/)).toBeNull();
  works();
  const arrive = slowly();
  button("Try again").focus();
  await user.keyboard("{Enter}");
  await waitFor(() => expect(box().queryByRole("button", { name: "Try again" })).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(button("Choose a file…"))); // the button went away with its alert
  await arrive();
  // By then somebody else can have made a certificate of that name, so the one that the list has is not told as imported.
  await waitFor(() => expect(line()).toBe(theirs()));
  expect(says()).toEqual([theirs()]);
  expect(screen.queryByText(/was imported/)).toBeNull();
  expect(screen.queryByRole("row", { selected: true })).toBeNull();
  expect(go.ImportCertificate).toHaveBeenCalledOnce();
});

// Signing in again takes away what the dialog has said, and has the vault read once more.
test("after no clear answer to an import and a new sign-in, the dialog still says what has come of the certificate", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const works = unread(Reason.OtherUser);
  uncertain(false);
  await user.click(button("Import…"));
  const change = await box().findByRole("button", { name: "Continue with that account" });
  works();
  await user.click(change);
  await waitFor(() => expect(line()).toBe(notIn));
  expect(box().queryByRole("alert")).toBeNull();
});

// The alert is about the file then, and the line below says what the vault has.
test("after no clear answer to an import, a choice that goes wrong keeps its own words, and the dialog still says what has come of the certificate", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const arrive = slowly();
  uncertain(false);
  await user.click(button("Import…"));
  await box().findByRole("alert");
  const message = "Strongroom cannot read the file as a PFX file with a certificate and its private key, nor as PEM";
  go.ChooseCertificateFile.mockRejectedValueOnce(trouble(Reason.Other, { message }));
  await user.click(button("Choose a file…"));
  await waitFor(() => expect(box().getByRole("alert").textContent).toBe(`That did not work${message}`));
  await arrive();
  await waitFor(() => expect(line()).toBe(notIn));
  expect(box().getByRole("alert").textContent).toBe(`That did not work${message}`);
  expect(go.ImportCertificate).toHaveBeenCalledOnce();
});

test("what goes wrong without a word of Go's is no clear answer to an import", async () => {
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  const read = reads();
  const arrive = slowly();
  uncertain(false, () => new Error("runtime error: index out of range"));
  await user.click(button("Import…"));
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked\s*The certificate may have been imported\. Strongroom reads the vault again to see whether it is there\.\s*Details\s*runtime error: index out of range$/);
  expect(box().queryByRole("group", { name: "File" })).toBeNull(); // nobody knows whether Go still has it
  expect(document.documentElement.outerHTML).not.toContain(secret);
  await waitFor(() => expect(reads()).toBe(read + 1));
  await arrive();
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^The list has no such certificate/));
});

// It may have been too late: Go may have sent the file by then. The answer that comes after all is nobody's.
test("giving up while Go asks about an import has the vault read again, and that vault alone says what has come of the certificate", async () => {
  let answer!: (imported: ReturnType<typeof item>) => void;
  go.ImportCertificate.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  await user.click(button("Import…"));
  const arrive = slowly();
  const read = reads();
  await user.click(button("Cancel"));
  await closed();
  expect(cancelled).toContain("ImportCertificate");
  expect(document.documentElement.outerHTML).not.toContain(secret); // the password has gone with the dialog
  await waitFor(() => expect(reads()).toBe(read + 1));
  const news = screen.getByText(mayBeIn).closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly", true]);
  // Until the list is there, no dialog asks for a certificate of that name.
  await begin(user);
  expect([off("Create…"), line()]).toEqual([true, "Reading the vault again, to see whether it has this certificate…"]);
  await user.click(button("Create…"));
  await user.click(button("Cancel"));
  await closed();
  expect(go.CreateCertificate).not.toHaveBeenCalled();
  // The user has turned to another vault when Go answers after all, and Azure has the certificate.
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  const made = item(Kind.Certificate, "tls");
  contents["payments-prod"] = [...contents["payments-prod"], made];
  await act(async () => answer(made));
  await arrive();
  const web = within(screen.getByRole("tabpanel", { name: "web-prod" }));
  await waitFor(() => expect(web.getAllByRole("row")).toHaveLength(2));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(web.queryByText(/tls/)).toBeNull();
  expect(web.queryByRole("row", { selected: true })).toBeNull();
  // The vault that was asked says it, where it is, and its tab says that there is something. The window has not
  // heard whether Go had sent anything when the user gave up, so it does not say whose certificate that is.
  await user.click(screen.getByRole("tab", { name: "payments-prod, not looked at yet" }));
  const told = screen.getByText(theirs()).closest("p")!;
  expect([told.className, !!told.closest("[role=status]"), told.closest("[role=tabpanel]")!.getAttribute("aria-label")]).toEqual(["partly", true, "payments-prod"]);
  expect(screen.queryByText(/was imported/)).toBeNull();
  expect(rows()).toContain("tls");
  expect(screen.queryByRole("row", { selected: true })).toBeNull(); // whoever has closed the dialog is at something else by now
  expect(go.ImportCertificate).toHaveBeenCalledOnce();
});

test("giving up on an import whose certificate the list does not have then says so, and nothing is sent again", async () => {
  go.ImportCertificate.mockImplementationOnce(never);
  const user = await open("payments-prod");
  await bring(user, "tls", secret);
  await user.click(button("Import…"));
  await user.click(button("Cancel"));
  await closed();
  const news = (await screen.findByText(notIn)).closest("p")!;
  expect([news.className, !!news.closest("[role=status]")]).toEqual(["partly", true]);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(go.ImportCertificate).toHaveBeenCalledOnce();
  // Another dialog begins with nothing chosen: neither the file nor its password has stayed.
  await user.click(await more());
  await user.click(entry("Import certificate…"));
  expect(box().getAllByRole("button").map((b) => b.textContent)).toEqual(["Cancel", "Choose a file…"]);
  expect(line()).toBe(""); // what was said before this dialog is not said in it
  await user.click(button("Choose a file…"));
  await box().findByLabelText("Name");
  expect([field("Name").value, field("Password").value]).toEqual(["", ""]);
});

// The list in the window can be hours old, and Go looks whether the name is free only after its question. Whoever
// gives up while that is open has sent nothing, and the window does not hear whether Go has.
test("giving up under a name that the list did not have does not say that a certificate was imported which the vault has by then, and the dialog that has its name stays", async () => {
  go.ImportCertificate.mockImplementationOnce(never); // Go's question is open
  const user = await open("payments-prod", "db-password");
  await waitFor(() => expect(rows()).toContain("pay"));
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Certificate, "shop", { created: days(-0.125) })]; // somebody else has made it three hours ago
  await bring(user, "shop", secret);
  await user.click(button("Import…"));
  const arrive = slowly();
  await user.click(button("Cancel"));
  await closed();
  // A dialog that is opened under that name before the list is there keeps its file and its password, and opens nothing.
  await bring(user, "shop", secret);
  await arrive();
  await waitFor(() => expect(line()).toBe(theirs("shop")));
  expect([field("Name").value, field("Password").value, off("Import…")]).toEqual(["shop", secret, false]);
  expect(file()[0]).toBe("tls.pfx");
  await user.click(button("Cancel"));
  await closed();
  expect(says()).toEqual([theirs("shop")]);
  expect(screen.getByText(theirs("shop")).closest("p")!.className).toBe("partly");
  expect(screen.queryByText(/was imported/)).toBeNull();
  expect(rows()).toContain("shop");
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  expect(go.ImportCertificate).toHaveBeenCalledOnce();
});

// Go looks whether the name is free before it sends anything, and whoever gives up meanwhile may have been in time. What the vault had all along is not what was asked for.
test("giving up under a name that the vault had before does not say that a certificate was imported or created, and opens nothing", async () => {
  const user = await open("payments-prod", "db-password");
  await waitFor(() => expect(rows()).toContain("pay")); // which the vault has had for 300 days
  const had = "The vault was read again. It has a certificate called pay, and it had one of that name before.";
  go.ImportCertificate.mockImplementationOnce(never);
  await bring(user, "pay", secret);
  await user.click(button("Import…"));
  const arrive = slowly();
  await user.click(button("Cancel"));
  await closed();
  expect(says()).toEqual(["The certificate pay may have been imported. Strongroom reads the vault again to see whether it is there."]);
  // A dialog that has the name, in any capitals, stays open with what was chosen in it, and says the same.
  await bring(user, "PAY", secret);
  expect([off("Import…"), line()]).toEqual([true, "Reading the vault again, to see whether it has this certificate…"]);
  await arrive();
  await waitFor(() => expect(off("Import…")).toBe(false));
  expect(line()).toBe(had);
  expect(box().queryByRole("alert")).toBeNull();
  expect(file()[0]).toBe("tls.pfx");
  expect([field("Name").value, field("Password").value]).toEqual(["PAY", secret]);
  await user.click(button("Cancel"));
  await closed();
  expect(says()).toEqual([had]);
  expect(screen.getByText(had).closest("p")!.className).toBe("partly");
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  // The same for a new certificate.
  go.CreateCertificate.mockImplementationOnce(never);
  await begin(user, "pay");
  await user.click(button("Create…"));
  await user.click(button("Cancel"));
  await closed();
  expect(says()).toEqual(["The certificate pay may have been created. Strongroom reads the vault again to see whether it is there."]);
  await arrive();
  await waitFor(() => expect(says()).toEqual([had]));
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  expect(screen.queryByText(/was (imported|created)/)).toBeNull();
  expect([go.ImportCertificate.mock.calls.length, go.CreateCertificate.mock.calls.length]).toEqual([1, 1]);
});

// The alert has said that the certificate may have been made. That is over, and the dialog says what the vault has.
// Go sends a certificate only under a name that it has found free a moment before, so the one that the list had
// was gone by then, and the one that the vault has now is not that one.
test("after no clear answer under a name that the list had before, the dialog stays and says that it cannot tell whose certificate the vault has", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toContain("pay"));
  await begin(user, "pay");
  const arrive = slowly();
  unsure(false);
  await user.click(button("Create…"));
  await box().findByRole("alert");
  await arrive();
  await waitFor(() => expect(off("Create…")).toBe(false));
  expect(box().queryByRole("alert")).toBeNull();
  expect(line()).toBe(theirs("pay"));
  expect(field("Name").value).toBe("pay");
  expect(screen.queryByRole("row", { selected: true })).toBeNull();
});

// Without a list from before, nobody knows whether the vault had the name then.
test("giving up under a name whose list was not there says that Strongroom cannot tell whether the certificate is the one that was asked for", async () => {
  const unknown = "The vault was read again. It has a certificate called pay. Strongroom cannot tell whether that is the one that was asked for, because it had no list of the vault's certificates before.";
  const arrive = slowly(); // the certificates are still on their way when the vault is open
  const user = await open("payments-prod", "db-password");
  go.ImportCertificate.mockImplementationOnce(never);
  await bring(user, "pay", secret);
  await user.click(button("Import…"));
  await user.click(button("Cancel"));
  await closed();
  // A dialog that has the name stays open here as well.
  await bring(user, "pay", secret);
  await arrive();
  await waitFor(() => expect(line()).toBe(unknown));
  expect(off("Import…")).toBe(false);
  await user.click(button("Cancel"));
  await closed();
  expect(says()).toEqual([unknown]);
  expect(screen.getByText(unknown).closest("p")!.className).toBe("partly");
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  // A list that could not be read is no list either, whatever was read of it.
  const works = unread(Reason.Unreachable);
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText(/Certificates are missing/);
  go.CreateCertificate.mockImplementationOnce(never);
  await begin(user, "pay");
  await user.click(button("Create…"));
  await user.click(button("Cancel"));
  await closed();
  works();
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await arrive();
  await waitFor(() => expect(says()).toContain(unknown));
  expect(screen.queryByText(/was (imported|created)/)).toBeNull();
});

// A sign-in has the vault read again while Go is still asked. What that reading lists can be what the try has made.
test("what the vault lists only after a try has begun is not what it had before", async () => {
  const user = await open("payments-prod");
  await begin(user);
  go.CreateCertificate.mockRejectedValueOnce(trouble(Reason.OtherUser, { message: "the Azure CLI is signed in as somebody else" }));
  await user.click(button("Create…"));
  let enter!: () => void;
  go.UseCLI.mockImplementationOnce(() => new Promise((resolve) => (enter = () => resolve(next(ada)))));
  await user.click(await box().findByRole("button", { name: "Continue with that account" }));
  // Asked for again while the Azure CLI is asked. Azure makes it, and its answer does not come.
  go.CreateCertificate.mockImplementationOnce((vault, spec) => {
    contents[vault] = [...contents[vault], item(Kind.Certificate, spec.name)];
    return never();
  });
  await user.click(button("Create…"));
  await act(async () => enter());
  await waitFor(() => expect(rows()).toContain("tls"));
  await user.click(button("Cancel"));
  await closed();
  await waitFor(() => expect(says()).toEqual([theirs()])); // and not that the vault had one of that name before
});

// The list that is there stays while the vault is read again, and it still tells what the vault had.
test("a certificate that is asked for while the vault is read again is told as made if the list before did not have it", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  unsure(false);
  await user.click(button("Create…"));
  await box().findByRole("alert");
  await user.type(field("Name"), "-2");
  unsure(true);
  await user.click(button("Create…"));
  await box().findByRole("alert");
  await arrive();
  await closed(); // the second one is there, and its name is in the field
  expect(screen.getByRole("region", { name: "tls-2" })).toBeTruthy();
  expect(says()).toEqual(["The certificate tls-2 was created.", notListed]);
});

// Azure may be at it whether the vault's tab is open or not. A tab that is opened again is a vault that knows nothing of before.
test("a certificate stays in doubt when its vault's tab is closed, and the vault says what has come of it when it is open again", async () => {
  const user = await open("payments-prod");
  uncertain(true); // Azure has it, and nobody hears so
  await bring(user, "tls", secret);
  const arrive = slowly();
  await user.click(button("Import…"));
  await box().findByRole("alert");
  await user.click(button("Cancel"));
  await closed();
  const maybe = "The certificate tls may have been imported. Strongroom reads the vault again to see whether it is there.";
  expect(says()).toEqual([maybe]);
  fireEvent.keyDown(document.body, { key: "w", ctrlKey: true });
  await waitFor(() => expect(screen.queryByRole("tab")).toBeNull());
  await arrive(); // what was asked for the closed tab is nobody's
  await user.click(screen.getByRole("button", { name: "payments-prod" }));
  await waitFor(() => expect(says()).toEqual([maybe]));
  // Until the list is there, the certificate is not asked for once more, in any capitals and in either dialog.
  await bring(user, "TLS", secret);
  expect([off("Import…"), line()]).toEqual([true, "Reading the vault again, to see whether it has this certificate…"]);
  await user.click(button("Import…"));
  await user.click(button("Cancel"));
  await closed();
  await begin(user, "tls");
  expect(off("Create…")).toBe(true);
  await user.click(button("Create…"));
  expect([go.ImportCertificate.mock.calls.length, go.CreateCertificate.mock.calls.length]).toEqual([1, 0]);
  await arrive();
  // Nobody knows for how long the tab was closed, and somebody else can have made a certificate of that name
  // meanwhile. So the one that the list has is not told as imported, and the dialog that has its name stays.
  await waitFor(() => expect([off("Create…"), line()]).toEqual([false, theirs()]));
  await user.click(button("Cancel"));
  await closed();
  expect(says()).toEqual([theirs()]);
  expect(screen.queryByRole("row", { selected: true })).toBeNull();
  // A tab that is opened after that has nothing in doubt, and says nothing of it.
  fireEvent.keyDown(document.body, { key: "w", ctrlKey: true });
  await waitFor(() => expect(screen.queryByRole("tab")).toBeNull());
  await user.click(screen.getByRole("button", { name: "payments-prod" }));
  await arrive();
  await waitFor(() => expect(rows()).toContain("tls"));
  expect(says()).toEqual([]);
  expect(screen.queryByText(/was imported/)).toBeNull();
  await begin(user, "tls-2");
  expect(off("Create…")).toBe(false);
});

// The doubt is about one vault. Another one has its own certificates under its own names.
test("a certificate in doubt in one vault does not hold back that name in another vault", async () => {
  const user = await open("payments-prod");
  go.ImportCertificate.mockImplementationOnce(never);
  await bring(user, "tls", secret);
  await user.click(button("Import…"));
  const arrive = slowly();
  await user.click(button("Cancel"));
  await closed();
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await waitFor(() => expect(screen.getAllByRole("tab")).toHaveLength(2));
  expect(says()).toEqual([]);
  await begin(user, "tls");
  expect(off("Create…")).toBe(false);
  await arrive();
});

// To Azure the name is the certificate, however it gets there.
test("a certificate that may have been made is not imported under its name either, and the dialog that has its name shows it as what it is", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  unsure(true);
  await user.click(button("Create…"));
  await box().findByRole("alert");
  await user.click(button("Cancel"));
  await closed();
  await bring(user, "TLS", secret);
  expect([off("Import…"), line()]).toEqual([true, "Reading the vault again, to see whether it has this certificate…"]);
  await user.click(button("Import…"));
  expect(go.ImportCertificate).not.toHaveBeenCalled();
  await arrive();
  await closed();
  expect(screen.getByRole("region", { name: "tls" })).toBeTruthy();
  expect(said("The certificate tls was created.")).toBeTruthy(); // nobody has imported it
  expect(screen.queryByText(/was imported/)).toBeNull();
});
