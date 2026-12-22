import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { Kind, Reason } from "./api";
import { contents, days, go, item, trouble } from "./test/go";
import { later, open } from "./test/setup";

const heads = () => screen.getAllByRole("columnheader").slice(0, -1).map((h) => h.textContent);
const names = () => screen.getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const box = () => within(screen.getByRole("dialog", { name: "Columns" }));
const listed = () => box().getAllByRole("checkbox").map((c) => `${(c as HTMLInputElement).checked ? "+" : "-"}${c.closest("label")!.textContent}`);
const choose = async (user: Awaited<ReturnType<typeof open>>) => user.click(await screen.findByRole("button", { name: "Choose columns" }));
const layout = () => screen.getAllByRole("row")[0].style.gridTemplateColumns;
/** line is between two headings. It is the left edge of the column that it is named after. */
const line = (column: string) => screen.findByRole("separator", { name: `Width of the ${column} column` });
const values = (edge: HTMLElement) => ["aria-valuemin", "aria-valuenow", "aria-valuemax"].map((name) => Number(edge.getAttribute(name)));
const press = (edge: Element, clientX: number) => fireEvent.pointerDown(edge, { clientX, pointerId: 7, button: 0 });
const move = (edge: Element, clientX: number) => fireEvent.pointerMove(edge, { clientX, pointerId: 7 });
const release = (edge: Element, clientX: number) => fireEvent.pointerUp(edge, { clientX, pointerId: 7 });

/** keeps has the settings remember the columns and how wide they are, as Go does. */
function keeps(columns: string[], columnWidths: Record<string, number> = {}) {
  const settings = go.Settings.getMockImplementation()!;
  go.Settings.mockImplementation(async () => ({ ...(await settings()), columns, columnWidths: { ...columnWidths } }));
  go.SetColumns.mockImplementation(async (chosen) => void (columns = chosen!));
  go.SetColumnWidth.mockImplementation(async (column, width) => {
    if (width) columnWidths[column] = width;
    else delete columnWidths[column];
  });
  return () => columns;
}

/** measured has the list be as wide as the test says, until it is restored. */
function measured(width: number) {
  const spy = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => width);
  return {
    to: (wide: number) => {
      width = wide;
      fireEvent.scroll(screen.getByRole("grid")); // which measures as well
    },
    restore: () => spy.mockRestore(),
  };
}

test("the user chooses the columns and their order", async () => {
  const kept = keeps(["expires", "updated"]);
  contents["payments-prod"] = [item(Kind.Secret, "a", { created: days(-400), contentType: "text/plain", tags: { owner: "ada", rotation: "quarterly" } })];
  const user = await open("payments-prod");
  await choose(user);
  expect(listed()).toEqual(["+Expires", "+Updated", "-Created", "-Content type", "-Tags"]);
  await user.click(box().getByRole("checkbox", { name: "Tags" }));
  await waitFor(() => expect(heads()).toEqual(["Name", "Expires", "Updated", "Tags"]));
  await user.click(box().getByRole("checkbox", { name: "Expires" }));
  await user.click(box().getByRole("checkbox", { name: "Content type" }));
  await user.click(box().getByRole("button", { name: "Move Content type to the left" }));
  await user.click(box().getByRole("button", { name: "Move Content type to the left" }));
  await user.click(box().getByRole("button", { name: "Move Content type to the left" })); // as far as it goes
  await user.click(box().getByRole("button", { name: "Move Updated to the right" }));
  await user.click(box().getByRole("checkbox", { name: "Created" }));
  expect(listed()).toEqual(["+Content type", "+Tags", "+Updated", "+Created", "-Expires"]);
  expect(box().queryByRole("button", { name: /Move Expires/ })).toBeNull();
  expect(kept()).toEqual(["type", "tags", "updated", "created"]);
  await user.click(box().getByRole("button", { name: "Done" }));
  await waitFor(() => expect(heads()).toEqual(["Name", "Content type", "Tags", "Updated", "Created"]));
  expect(screen.getAllByRole("gridcell").slice(1, -1).map((c) => c.textContent)).toEqual(["text/plain", "owner: ada, rotation: quarterly", "40 days ago", "13 months ago"]);
});

test("columns are chosen with the keyboard as well, and the focus stays", async () => {
  keeps(["expires", "updated"]);
  const user = await open("payments-prod");
  await choose(user);
  box().getByRole("button", { name: "Move Updated to the left" }).focus();
  await user.keyboard("{Enter}");
  expect(listed().slice(0, 2)).toEqual(["+Updated", "+Expires"]);
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Move Updated to the left" }));
  await user.keyboard("{Enter}");
  expect(go.SetColumns).toHaveBeenCalledOnce(); // it is the first one already
});

test("the list is never sorted by what cannot be seen", async () => {
  keeps(["expires", "updated"]);
  contents["payments-prod"] = [item(Kind.Secret, "a", { updated: days(-3) }), item(Kind.Secret, "b", { updated: days(-1) })];
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Updated" }));
  expect(names()).toEqual(["b", "a"]);
  await choose(user);
  await user.click(box().getByRole("checkbox", { name: "Updated" }));
  await waitFor(() => expect(names()).toEqual(["a", "b"]));
  expect(screen.getByRole("columnheader", { name: "Name", hidden: true }).getAttribute("aria-sort")).toBe("ascending");
});

test("sorting by the other columns puts empty ones last", async () => {
  keeps(["type", "tags", "created"]);
  contents["payments-prod"] = [
    item(Kind.Secret, "a", { created: days(-1) }),
    item(Kind.Secret, "b", { created: days(-3), contentType: "text/plain", tags: { owner: "zoe" } }),
    item(Kind.Secret, "c", { created: days(-2), contentType: "application/json", tags: { owner: "ada" } }),
  ];
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Content type" }));
  expect(names()).toEqual(["c", "b", "a"]);
  await user.click(screen.getByRole("button", { name: "Tags" }));
  expect(names()).toEqual(["c", "b", "a"]);
  await user.click(screen.getByRole("button", { name: "Created" }));
  expect(names()).toEqual(["a", "c", "b"]); // the newest first, as with changes
});

test("a narrow list keeps the column that it is sorted by", async () => {
  keeps(["tags", "created", "expires"]);
  let width = 900;
  const measured = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => width);
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Expires" }));
  width = 420;
  fireEvent.scroll(screen.getByRole("grid"));
  expect(heads()).toEqual(["Name", "Expires"]);
  width = 600;
  fireEvent.scroll(screen.getByRole("grid"));
  expect(heads()).toEqual(["Name", "Tags", "Expires"]); // in the user's order
  measured.mockRestore();
});

test("a narrow list leaves out the last columns", async () => {
  keeps(["tags", "created", "expires"]);
  let width = 0;
  const measured = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => width);
  await open("payments-prod");
  const grid = await screen.findByRole("grid");
  const shown = (at: number) => {
    width = at;
    fireEvent.scroll(grid); // which measures as well
    return heads();
  };
  expect(shown(900)).toEqual(["Name", "Tags", "Created", "Expires"]);
  expect(shown(600)).toEqual(["Name", "Tags", "Created"]);
  expect(shown(300)).toEqual(["Name"]);
  // Long names come before empty space in other columns.
  shown(1200);
  expect(layout()).toBe("minmax(0px, 1fr) 240px 116px 200px 42px");
  shown(850);
  expect(layout()).toBe("minmax(0px, 1fr) 140px 116px 160px 42px");
  measured.mockRestore();
});

test("columns that cannot be saved", async () => {
  const user = await open("payments-prod");
  go.SetColumns.mockRejectedValueOnce(trouble(Reason.Other, { message: "the disk is full" }));
  await choose(user);
  await user.click(box().getByRole("checkbox", { name: "Tags" }));
  expect((await box().findByRole("alert")).textContent).toContain("The disk is full");
});

test("every column but the name has a line on its left that sizes it", async () => {
  keeps(["expires", "updated", "tags"]);
  await open("payments-prod");
  expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 240px 42px");
  expect(screen.getAllByRole("separator").map((s) => s.getAttribute("aria-label")).filter((l) => l?.endsWith("column"))).toEqual([
    "Width of the Expires column",
    "Width of the Updated column",
    "Width of the Tags column",
  ]);
  // No narrower than its heading, and no wider than 480 pixels.
  expect(values(await line("Expires"))).toEqual([80, 200, 480]);
  expect(values(await line("Updated"))).toEqual([88, 116, 480]);
  expect(values(await line("Tags"))).toEqual([64, 240, 480]);
  const edge = await line("Tags");
  expect(edge.getAttribute("aria-valuetext")).toBe("240 pixels");
  expect(edge.getAttribute("aria-orientation")).toBe("vertical");
  expect(edge.tabIndex).toBe(0);
  // Each line is in the heading on its left, after the button that sorts by it.
  expect(heads()).toEqual(["Name", "Expires", "Updated", "Tags"]);
  expect(edge.closest("[role=columnheader]")!.textContent).toBe("Updated");
  expect((await line("Expires")).closest("[role=columnheader]")!.textContent).toBe("Name");
});

test("the widths of the other columns are those of Go, by their names", async () => {
  keeps(["expires", "updated", "created", "type", "tags"], { created: 88, type: 116, tags: 320, expires: 480 });
  await open("payments-prod");
  expect(layout()).toBe("minmax(0px, 1fr) 480px 116px 88px 116px 320px 42px");
  expect(values(await line("Created"))).toEqual([88, 88, 480]);
  expect(values(await line("Content type"))).toEqual([116, 116, 480]);
  expect(go.SetColumnWidth).not.toHaveBeenCalled();
});

test("a line follows the pointer, and Go hears of the width at the end", async () => {
  const widths = {};
  keeps(["expires", "updated", "tags"], widths);
  await open("payments-prod");
  const edge = await line("Tags");
  move(edge, 500); // the pointer only passes
  press(edge, 700);
  move(edge, 640); // to the left, which makes the column on the right of the line wider
  expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 300px 42px");
  expect(values(edge)).toEqual([64, 300, 480]);
  // The rows are laid out as the headings are.
  expect(new Set(screen.getAllByRole("row").map((r) => r.style.gridTemplateColumns))).toEqual(new Set([layout()]));
  move(edge, 0);
  expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 480px 42px");
  move(edge, 2000);
  expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 64px 42px");
  move(edge, 620.4);
  expect(go.SetColumnWidth).not.toHaveBeenCalled();
  release(edge, 620.4);
  expect(go.SetColumnWidth).toHaveBeenCalledExactlyOnceWith("tags", 320);
  expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 320px 42px");
  await waitFor(() => expect(go.Settings).toHaveBeenCalledTimes(2));
  await later(50);
  expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 320px 42px");
  expect(new Set(screen.getAllByRole("row").map((r) => r.style.gridTemplateColumns))).toEqual(new Set([layout()]));
  expect(widths).toEqual({ tags: 320 });
});

test("a press on a line that does not move leaves its column as wide as it was", async () => {
  keeps(["expires", "updated"], { expires: 100 });
  await open("payments-prod");
  const edge = await line("Expires");
  press(edge, 600);
  release(edge, 600);
  expect(layout()).toBe("minmax(0px, 1fr) 100px 116px 42px");
  press(edge, 600);
  move(edge, 560);
  expect(layout()).toBe("minmax(0px, 1fr) 140px 116px 42px");
  move(edge, 600); // and back
  release(edge, 600);
  expect(layout()).toBe("minmax(0px, 1fr) 100px 116px 42px");
  expect(go.SetColumnWidth).not.toHaveBeenCalled();
});

test("a double click on a line puts its column back", async () => {
  const widths = { tags: 320, expires: 100 };
  keeps(["expires", "updated", "tags"], widths);
  const user = await open("payments-prod");
  expect(layout()).toBe("minmax(0px, 1fr) 100px 116px 320px 42px");
  await user.dblClick(await line("Tags"));
  expect(go.SetColumnWidth).toHaveBeenCalledExactlyOnceWith("tags", 0);
  await waitFor(() => expect(go.Settings).toHaveBeenCalledTimes(2));
  expect(layout()).toBe("minmax(0px, 1fr) 100px 116px 240px 42px");
  expect(widths).toEqual({ expires: 100 });
});

test("the keys move a line, and the list keeps its row", async () => {
  keeps(["expires", "updated"]);
  const user = await open("payments-prod", "db-password");
  const selected = () => screen.getAllByRole("row").filter((r) => r.getAttribute("aria-selected") === "true").map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
  expect(selected()).toEqual(["db-password"]);
  (await line("Expires")).focus();
  const step = async (key: string, width: number, shows: number) => {
    await user.keyboard(key);
    expect(go.SetColumnWidth).toHaveBeenLastCalledWith("expires", width);
    await waitFor(() => expect(layout()).toBe(`minmax(0px, 1fr) ${shows}px 116px 42px`));
  };
  await step("{ArrowLeft}", 216, 216); // the line goes left, and the column on its right gets wider
  await step("{ArrowRight}", 200, 200);
  await step("{ArrowRight}", 184, 184);
  await step("{End}", 480, 480);
  await step("{Home}", 80, 80);
  await step("{Enter}", 0, 200);
  expect(go.SetColumnWidth).toHaveBeenCalledTimes(6);
  expect(selected()).toEqual(["db-password"]); // Home and End are not for the rows here
});

// The line of a column goes away with it. The keyboard must not be on the line of the next column then, which a
// second Enter would put back as well, without anybody seeing which one it is.
test("Enter on the line of a column that drops out leaves the keyboard on the heading beside it", async () => {
  keeps(["tags", "created", "expires"], { tags: 64, created: 88, expires: 180 });
  const list = measured(580);
  const user = await open("payments-prod");
  await user.click(screen.getByRole("button", { name: "Expires" })); // sorted by it, so that Created is the first to go
  list.to(580);
  expect(layout()).toBe("minmax(0px, 1fr) 64px 88px 180px 42px");
  (await line("Created")).focus();
  await user.keyboard("{Enter}"); // as wide as it is by itself, for which there is no room
  await waitFor(() => expect(heads()).toEqual(["Name", "Tags", "Expires"]));
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Tags" }));
  await user.keyboard("{Enter}"); // which sorts by that heading, as everybody can see
  await later(50);
  expect(screen.getByRole("columnheader", { name: "Tags" }).getAttribute("aria-sort")).toBe("ascending");
  expect(go.SetColumnWidth.mock.calls).toEqual([["created", 0]]);
  list.restore();
});

test("a drag on a line does not sort, and a press on a heading does not size", async () => {
  keeps(["expires", "updated"]);
  contents["payments-prod"] = [item(Kind.Secret, "a", { updated: days(-3) }), item(Kind.Secret, "b", { updated: days(-1) })];
  const user = await open("payments-prod");
  const sorts = () => screen.getAllByRole("columnheader").slice(0, -1).map((h) => h.getAttribute("aria-sort"));
  const edge = await line("Updated");
  press(edge, 600);
  move(edge, 560);
  release(edge, 560);
  fireEvent.click(edge); // as every press ends
  await user.dblClick(edge);
  expect(sorts()).toEqual(["ascending", "none", "none"]);
  expect(names()).toEqual(["a", "b"]);
  expect(go.SetColumnWidth.mock.calls).toEqual([["updated", 156], ["updated", 0]]);
  await waitFor(() => expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 42px"));

  // A hand that slips on the heading still sorts, and sizes nothing.
  const heading = screen.getByRole("button", { name: "Updated" });
  press(heading, 600);
  move(heading, 560);
  release(heading, 560);
  await user.click(heading);
  expect(sorts()).toEqual(["none", "none", "descending"]);
  expect(names()).toEqual(["b", "a"]);
  expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 42px");
  expect(go.SetColumnWidth).toHaveBeenCalledTimes(2);
});

test("a column that is taken out and in again is as wide as it was, in every vault", async () => {
  keeps(["expires", "tags"], { tags: 320 });
  const user = await open("payments-prod");
  expect(layout()).toBe("minmax(0px, 1fr) 200px 320px 42px");
  await choose(user);
  await user.click(box().getByRole("checkbox", { name: "Tags" }));
  await waitFor(() => expect(layout()).toBe("minmax(0px, 1fr) 200px 42px"));
  await user.click(box().getByRole("checkbox", { name: "Tags" }));
  await waitFor(() => expect(layout()).toBe("minmax(0px, 1fr) 200px 320px 42px"));
  await user.click(box().getByRole("button", { name: "Done" }));
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await waitFor(() => expect(screen.getByRole("tab", { name: "web-prod" }).getAttribute("aria-selected")).toBe("true"));
  expect(layout()).toBe("minmax(0px, 1fr) 200px 320px 42px");
  expect(go.SetColumnWidth).not.toHaveBeenCalled();
});

// The names keep the room that they have in a list of that width: 240 pixels where the other columns are at
// their widest, and 186 where they are not.
test("a line goes no further than the names have room", async () => {
  keeps(["tags", "created", "expires"]);
  const list = measured(900);
  await open("payments-prod");
  list.to(900);
  expect(layout()).toBe("minmax(0px, 1fr) 240px 116px 200px 42px");
  expect(values(await line("Tags"))).toEqual([64, 240, 286]);
  expect(values(await line("Expires"))).toEqual([80, 200, 246]);
  press(await line("Tags"), 400);
  move(await line("Tags"), 0);
  expect(layout()).toBe("minmax(0px, 1fr) 286px 116px 200px 42px");
  release(await line("Tags"), 0);
  expect(go.SetColumnWidth).toHaveBeenCalledExactlyOnceWith("tags", 286);
  expect(layout()).toBe("minmax(0px, 1fr) 286px 116px 200px 42px"); // and the others are as wide as before
  list.to(700);
  expect(layout()).toBe("minmax(0px, 1fr) 286px 116px 42px"); // which leaves no room for the last one
  expect(values(await line("Tags"))).toEqual([64, 286, 286]);
  list.restore();
});

test("a column that was made wide leaves less room for the last ones", async () => {
  keeps(["tags", "created", "expires"], { tags: 480 });
  const list = measured(900);
  await open("payments-prod");
  list.to(900);
  expect(heads()).toEqual(["Name", "Tags", "Created"]);
  expect(layout()).toBe("minmax(0px, 1fr) 480px 116px 42px");
  list.to(1100);
  expect(layout()).toBe("minmax(0px, 1fr) 480px 116px 200px 42px");
  list.to(1000);
  expect(layout()).toBe("minmax(0px, 1fr) 480px 116px 160px 42px");
  list.to(700);
  expect(heads()).toEqual(["Name"]);
  expect(go.SetColumnWidth).not.toHaveBeenCalled();
  list.restore();
});

// More room could bring a column back, or make the others wider. That would move the line away from the pointer.
test("while a line is dragged, the other columns stay as they are", async () => {
  keeps(["tags", "created", "expires"]);
  const list = measured(760);
  await open("payments-prod");
  list.to(760);
  expect(layout()).toBe("minmax(0px, 1fr) 140px 116px 160px 42px");
  expect(values(await line("Expires"))).toEqual([80, 160, 260]); // which leaves 186 pixels for the names
  press(await line("Expires"), 500);
  move(await line("Expires"), 580);
  expect(layout()).toBe("minmax(0px, 1fr) 140px 116px 80px 42px");
  release(await line("Expires"), 580);
  expect(layout()).toBe("minmax(0px, 1fr) 240px 116px 80px 42px"); // for which there is room now
  await waitFor(() => expect(go.Settings).toHaveBeenCalledTimes(2));

  list.to(540);
  expect(heads()).toEqual(["Name", "Tags", "Created"]);
  expect(layout()).toBe("minmax(0px, 1fr) 140px 116px 42px");
  press(await line("Tags"), 300);
  move(await line("Tags"), 376);
  expect(layout()).toBe("minmax(0px, 1fr) 64px 116px 42px");
  release(await line("Tags"), 376);
  expect(heads()).toEqual(["Name", "Tags", "Created", "Expires"]);
  expect(layout()).toBe("minmax(0px, 1fr) 64px 116px 80px 42px");
  expect(go.SetColumnWidth.mock.calls).toEqual([["expires", 80], ["tags", 64]]);
  list.restore();
});

// Go gets one width at a time, whichever column it is of. What waits for that is the last width of each.
test("the widths of two columns that wait for Go are both saved", async () => {
  const widths: Record<string, number> = {};
  keeps(["expires", "updated", "tags"], widths);
  const answers: (() => void)[] = [];
  go.SetColumnWidth.mockImplementation(
    (column, width) =>
      new Promise((resolve) =>
        answers.push(() => {
          if (width) widths[column] = width;
          else delete widths[column];
          resolve();
        }),
      ),
  );
  const answer = async (i: number) => {
    await waitFor(() => expect(answers.length).toBeGreaterThan(i));
    await act(async () => answers[i]());
  };
  const user = await open("payments-prod");
  (await line("Tags")).focus();
  await user.keyboard("{ArrowLeft}");
  (await line("Updated")).focus();
  await user.keyboard("{ArrowLeft}");
  (await line("Tags")).focus();
  await user.keyboard("{Home}");
  (await line("Updated")).focus();
  await user.keyboard("{End}");
  expect(go.SetColumnWidth.mock.calls).toEqual([["tags", 256]]);
  for (const i of [0, 1, 2]) await answer(i);
  await later(50);
  expect(go.SetColumnWidth.mock.calls).toEqual([["tags", 256], ["updated", 480], ["tags", 64]]);
  expect(widths).toEqual({ updated: 480, tags: 64 });
  expect(layout()).toBe("minmax(0px, 1fr) 200px 480px 64px 42px");
  // Once Go has them all, this list holds on to none of them: another vault's list can put a column back.
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await user.dblClick(await line("Updated"));
  await answer(3);
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  await waitFor(() => expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 64px 42px"));
});

test("a width that cannot be saved says so, and the column is as wide as before", async () => {
  keeps(["expires", "updated"]);
  go.SetColumnWidth.mockRejectedValue(trouble(Reason.Other, { message: "the disk is full" }));
  await open("payments-prod");
  const edge = await line("Updated");
  press(edge, 600);
  move(edge, 560);
  release(edge, 560);
  expect(layout()).toBe("minmax(0px, 1fr) 200px 156px 42px");
  expect(await screen.findByText("The disk is full")).toBeTruthy();
  await waitFor(() => expect(layout()).toBe("minmax(0px, 1fr) 200px 116px 42px"));
});
