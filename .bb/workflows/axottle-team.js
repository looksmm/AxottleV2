export const meta = {
  name: "axottle-team",
  description: "Разработка по задачам с отдельной проверкой кода, поведения и прав доступа",
  phases: [
    { title: "Разработка" },
    { title: "Независимая проверка" },
    { title: "Доработка" },
    { title: "Повторная проверка" }
  ],
  inputSchema: {
    type: "object",
    required: ["goal", "contract", "tasks"],
    additionalProperties: false,
    properties: {
      goal: { type: "string", minLength: 1 },
      contract: { type: "string", minLength: 1 },
      tasks: {
        type: "array", minItems: 1, maxItems: 3,
        items: {
          type: "object", additionalProperties: false,
          required: ["id", "role", "scope", "task", "acceptance"],
          properties: {
            id: { type: "string", minLength: 1 },
            role: { type: "string", minLength: 1 },
            scope: { type: "string", minLength: 1 },
            task: { type: "string", minLength: 1 },
            acceptance: { type: "string", minLength: 1 }
          }
        }
      }
    }
  }
};

const ids = args.tasks.map(t => t.id);
if (new Set(ids).size !== ids.length) throw Error("Повторяется номер задачи");
const context = [
  "Проект AxottleV2. " + args.goal,
  args.contract,
  "Работай только с локальными исходниками и тестовыми данными. Другие участники работают в этом же каталоге. Сохраняй чужие изменения. Не запускай другие потоки и агентов, не выполняй git add/commit/push, не обращайся к внешним системам, секретам, рабочим серверам или SSH. Публикацией и интеграцией занимается руководитель. Пиши по-русски.",
].join("\n");

const workSchema = {
  type: "object", required: ["status", "files", "evidence"],
  properties: {
    status: { type: "string", enum: ["implemented", "blocked"] },
    files: { type: "array", items: { type: "string" } },
    evidence: { type: "string", minLength: 1, maxLength: 1100 }
  }
};
const reviewSchema = {
  type: "object", required: ["evidence", "findings"],
  properties: {
    evidence: { type: "string", minLength: 1, maxLength: 900 },
    findings: {
      type: "array", items: {
        type: "object", required: ["owner", "issue", "check"],
        properties: {
          owner: { type: "string", enum: ids.concat(["lead"]) },
          issue: { type: "string", minLength: 1 },
          check: { type: "string", minLength: 1 }
        }
      }
    }
  }
};
const inspectors = [
  ["Code Reviewer", "Сопоставь реализацию с контрактом. Проверь логику, границы ответственности, ошибки, лишнюю работу и регрессии."],
  ["QA", "Самостоятельно выполни доступные локальные проверки, сопоставь поведение с критериями и укажи непроверенные сценарии. Воспроизведи каждый заявленный дефект."],
  ["Security Engineer", "Проверь защитные требования к правам, изоляции проектов и сохранению управления. Только локальный обзор изменений и штатные тесты, без сетевых проверок."]
];

async function develop(tasks, phaseName, findings) {
  // Integration checks need all parts of the same feature to be present.
  return parallel(tasks.map(t => () => agent([
    context, t.role + " · " + t.id, "Меняй только " + t.scope,
    t.task, "Приёмка. " + t.acceptance,
    findings.length ? "Проверь замечания и исправь подтверждённые в своей области. " +
      JSON.stringify(findings.filter(f => f.owner === t.id)) : "Внеси изменения в файлы и проверь их.",
    "Укажи изменённые пути и результат проверок. Если задачу выполнить нельзя, сообщи blocked с причиной."
  ].join("\n"), { label: t.id + " · " + t.role, phase: phaseName, schema: workSchema })));
}
async function inspect(results, phaseName) {
  const manifest = args.tasks.map((t, i) => ({ ...t, result: results[i] }));
  return parallel(inspectors.map(([label, focus]) => () => agent([
    context, label + ". " + focus,
    "Не меняй исходники. Проверяй содержимое файлов, включая незарегистрированные в Git. Отчёт исполнителя сам по себе ничего не доказывает.",
    JSON.stringify(manifest),
    "Для каждого конкретного замечания укажи номер задачи, место, влияние и способ повторной проверки. Для общих проблем укажи lead. Не принимай отсутствующую реализацию. Если проверка заблокирована, передай причину руководителю."
  ].join("\n"), { label, phase: phaseName, schema: reviewSchema })));
}

const results = await develop(args.tasks, "Разработка", []);
const incomplete = () => results.some(r => !r || r.status !== "implemented" || !r.files.length);
if (incomplete()) return { status: "needs-lead", ids, results };
let reviews = await inspect(results, "Независимая проверка");
if (reviews.some(r => !r)) return { status: "needs-lead", ids, results, reviews };
const findings = reviews.flatMap(r => r.findings);
const redo = args.tasks.filter(t => findings.some(f => f.owner === t.id));
if (redo.length) {
  log("Один цикл исправлений. Задачи " + redo.map(t => t.id).join(", "));
  const revised = await develop(redo, "Доработка", findings);
  redo.forEach((t, i) => { results[ids.indexOf(t.id)] = revised[i]; });
  if (!incomplete()) reviews = await inspect(results, "Повторная проверка");
}
const pending = incomplete() || reviews.some(r => !r || r.findings.length > 0) || findings.some(f => f.owner === "lead");
return { status: pending ? "needs-lead" : "ready-for-integration", ids, results, reviews, findings };
