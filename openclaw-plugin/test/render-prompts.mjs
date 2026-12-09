import { readFileSync } from "node:fs";

export function renderTestPrompts(requests) {
  return requests.map(({ id, inputs = {} }) => {
    const file = new URL(`../../internal/taba/defaults/prompts/openclaw/${id.slice("openclaw.".length)}.md`, import.meta.url);
    const template = readFileSync(file, "utf8").split("\n---\n")[1].trimEnd();
    return template.replace(/{{(\w+)}}/g, (_, key) => {
      if (!(key in inputs)) throw new Error(`missing ${key}`);
      return inputs[key];
    });
  });
}

export function promptRenderReply(options) {
  const requests = JSON.parse(options.input);
  const rendered = renderTestPrompts(requests);
  const data = rendered.map((text, index) => ({ text, provenance: { id: requests[index].id } }));
  return { code: 0, stdout: JSON.stringify({ ok: true, data }) };
}
