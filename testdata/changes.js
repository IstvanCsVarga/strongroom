// Creates a secret and exports a certificate in the app's own page. The test
// answers the questions of the system.
import { click, find, report, run, wait } from "/person.js";

const value = "typed by\nthe user";

run(async () => {
  await click("nav button", "payments-prod");
  await find("[role=gridcell].name", "smtp-password");
  await click("button", "New secret");
  const name = await find("dialog input");
  await click("dialog button", "Create");
  await report(`goes to what is missing: ${document.activeElement === name}`);
  document.execCommand("insertText", false, "smtp-login");

  const field = await find(".typed input");
  field.focus();
  await report(`paste ${JSON.stringify(value.slice(0, -1).replaceAll("\n", "\r\n"))}`); // as if it was copied on Windows
  for (let i = 0; i < 60 && !field.value; i++) await wait(50);
  document.execCommand("insertText", false, value.at(-1)); // what stands for the line break has to survive typing
  await report(`hidden: ${field.type}`);
  await click("button", "Show the value");
  await report(`pasted: ${(await find("dialog textarea")).value === value}`);

  await click("dialog button", "Create");
  await report("press Cancel");
  await wait(500);
  await report(`after no: ${(await find("dialog textarea")).value === value}`);
  await click("dialog button", "Create");
  await report("press Create");
  await find(".details h2", "smtp-login");
  await report(`created: ${document.querySelector(".row[aria-selected=true] .name").textContent.trim()}`);
  await report(`left in the page: ${document.documentElement.outerHTML.includes("typed by")}`);
  await click("button", "Show value");
  await report(`shown: ${(await find("pre")).textContent === value}`);

  await click("[role=gridcell].name", "pay-contoso-example");
  await report("save");
  await find("button", "Copy its password");
});
