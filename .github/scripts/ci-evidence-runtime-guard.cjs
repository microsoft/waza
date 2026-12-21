const { posix } = require("node:path");
const ts = require("../../web/node_modules/typescript");

const helperFile = "/e2e/rejecting-copilot-cli.ts";
const runnerFile = "/e2e/runner-negotiation.spec.ts";
const startupTitle = "Copilot profile validates offline and reports guarded native startup without inference";
const guardKey = "COPILOT_CLI_PATH";
const dedicatedKey = "WAZA_E2E_REJECTING_COPILOT_CLI_PATH";
const fallback = "/usr/bin/false";
const childModules = new Set(["child_process", "node:child_process"]);
const childMethods = new Set(["exec", "execSync", "execFile", "execFileSync", "fork", "spawn", "spawnSync"]);
const unknown = Symbol("unknown property");
const tripwire = Symbol("dedicated tripwire");
const startup = Symbol("startup rejector");

function walk(node, visit) {
  visit(node);
  ts.forEachChild(node, (child) => walk(child, visit));
}

function fail(node, reason) {
  const file = node.getSourceFile();
  const { line, character } = file.getLineAndCharacterOfPosition(node.getStart(file));
  throw new Error(`${file.fileName}:${line + 1}:${character + 1}: ${reason}`);
}

function unwrap(node) {
  while (node && (ts.isParenthesizedExpression(node) || ts.isAsExpression(node) ||
      ts.isSatisfiesExpression(node) || ts.isTypeAssertionExpression(node) || ts.isNonNullExpression(node))) {
    node = node.expression;
  }
  return node;
}

function literal(node) {
  node = unwrap(node);
  if (node && (ts.isStringLiteralLike(node) || ts.isNumericLiteral(node))) return node.text;
}

function propertyName(name) {
  if (ts.isIdentifier(name)) return name.text;
  if (ts.isComputedPropertyName(name)) return literal(name.expression);
  return literal(name);
}

function memberName(node) {
  if (ts.isPropertyAccessExpression(node)) return node.name.text;
  if (ts.isElementAccessExpression(node)) return literal(node.argumentExpression);
}

function dedicatedEnvReference(node) {
  if (memberName(node) !== dedicatedKey) return false;
  const env = unwrap(node.expression);
  if (memberName(env) !== "env") return false;
  const owner = unwrap(env.expression);
  return (ts.isIdentifier(owner) && owner.text === "process") ||
    (memberName(owner) === "process" && ts.isIdentifier(unwrap(owner.expression)) &&
      unwrap(owner.expression).text === "globalThis");
}

function importBinding(symbol) {
  const decl = symbol?.declarations?.[0];
  if (!decl) return undefined;
  if (ts.isImportSpecifier(decl)) {
    if (decl.isTypeOnly || decl.parent.parent.isTypeOnly) return undefined;
    return {
      local: decl.name,
      name: (decl.propertyName ?? decl.name).text,
      module: decl.parent.parent.parent.moduleSpecifier.text,
    };
  }
  if (ts.isNamespaceImport(decl) || (ts.isImportClause(decl) && decl.name)) {
    const clause = ts.isNamespaceImport(decl) ? decl.parent : decl;
    if (!clause.isTypeOnly) return { local: decl.name, module: clause.parent.moduleSpecifier.text };
  }
}

function oneReturn(node) {
  const body = node.body?.statements;
  if (body?.length === 1 && ts.isReturnStatement(body[0])) return unwrap(body[0].expression);
}

// The first possible writer when walking backwards owns the key.
function readKey(node, key, helperCall = () => undefined) {
  node = unwrap(node);
  if (!node) return undefined;
  if (key === guardKey && ts.isCallExpression(node)) return helperCall(node) ?? unknown;
  if (!ts.isObjectLiteralExpression(node)) return unknown;
  for (const property of [...node.properties].reverse()) {
    if (ts.isSpreadAssignment(property)) {
      const value = readKey(property.expression, key, helperCall);
      if (value !== undefined) return value;
      continue;
    }
    const name = propertyName(property.name);
    if (name === undefined || name === "__proto__") return unknown;
    if (name !== key) continue;
    if (ts.isPropertyAssignment(property)) return property.initializer;
    if (ts.isShorthandPropertyAssignment(property)) return property.name;
    if (ts.isGetAccessorDeclaration(property)) return oneReturn(property) ?? unknown;
    return unknown;
  }
}

function optionsEnv(call, method) {
  const args = call.arguments;
  if (args.some(ts.isSpreadElement)) return unknown;
  const second = unwrap(args[1]);
  const hasArgv = !["exec", "execSync"].includes(method) && second && ts.isArrayLiteralExpression(second);
  return readKey(args[hasArgv ? 2 : 1], "env");
}

function inScope(node, predicate) {
  for (let parent = node.parent; parent; parent = parent.parent) {
    if (predicate(parent)) return true;
  }
  return false;
}

function bindingSymbol(node, checker) {
  if (!node || !ts.isIdentifier(node)) return undefined;
  if (ts.isShorthandPropertyAssignment(node.parent) && node === node.parent.name) {
    return checker.getShorthandAssignmentValueSymbol(node.parent);
  }
  return checker.getSymbolAtLocation(node);
}

function isBinding(node, name, checker) {
  return !!name && bindingSymbol(unwrap(node), checker) === checker.getSymbolAtLocation(name);
}

function verifyHelper(source, checker) {
  const constants = new Map();
  const functions = new Map();
  for (const statement of source.statements) {
    if (ts.isVariableStatement(statement) && (statement.declarationList.flags & ts.NodeFlags.Const)) {
      for (const decl of statement.declarationList.declarations) constants.set(decl.name.getText(), decl);
    } else if (ts.isFunctionDeclaration(statement) && statement.name) {
      functions.set(statement.name.text, statement);
    }
  }
  const dedicated = constants.get("dedicatedPath");
  const reject = constants.get("rejectingCopilotCLIPath");
  const start = constants.get("startupRejectingCopilotCLIPath");
  const guard = unwrap(dedicated?.initializer);
  if (!guard || !dedicatedEnvReference(guard)) fail(dedicated ?? source, "missing dedicated tripwire binding");
  const rejectValue = reject?.initializer;
  if (!rejectValue || !ts.isBinaryExpression(rejectValue) || rejectValue.operatorToken.kind !== ts.SyntaxKind.QuestionQuestionToken ||
      !isBinding(rejectValue.left, dedicated.name, checker) || literal(rejectValue.right) !== fallback) {
    fail(reject ?? source, "invalid tripwire path binding");
  }
  if (literal(start?.initializer) !== fallback || !exported(start.parent.parent)) {
    fail(start ?? source, "invalid startup rejector binding");
  }
  for (const [name, path] of [["tripwireChildEnv", reject], ["startupRejectingChildEnv", start]]) {
    const fn = functions.get(name);
    const value = fn && readKey(oneReturn(fn), guardKey);
    if (!value || value === unknown || !exported(fn) || fn.asteriskToken ||
        hasModifier(fn, ts.SyntaxKind.AsyncKeyword) || !isBinding(value, path.name, checker)) {
      fail(fn ?? source, `${name} must return its matching effective ${guardKey}`);
    }
  }
  return { functions, start, guard };
}

function exported(node) {
  return hasModifier(node, ts.SyntaxKind.ExportKeyword);
}

function hasModifier(node, kind) {
  return node.modifiers?.some((modifier) => modifier.kind === kind);
}

function makeProgram(sources) {
  const files = new Map(Object.entries(sources).map(([name, text]) =>
    [name, ts.createSourceFile(name, text, ts.ScriptTarget.Latest, true)]));
  return ts.createProgram([...files.keys()], { allowJs: true, noLib: true, noResolve: true, types: [] }, {
    getSourceFile: (name) => files.get(name),
    getDefaultLibFileName: () => "",
    writeFile: () => { throw new Error("runtime-guard checker must not emit sources"); },
    getCurrentDirectory: () => "/",
    getCanonicalFileName: (name) => name,
    useCaseSensitiveFileNames: () => true,
    fileExists: (name) => files.has(name),
    readFile: (name) => sources[name],
    getNewLine: () => "\n",
  });
}

function checkRuntimeGuard(sources) {
  const program = makeProgram(sources);
  const diagnostic = program.getSyntacticDiagnostics()[0];
  if (diagnostic) {
    const message = ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n");
    const { line, character } = diagnostic.file.getLineAndCharacterOfPosition(diagnostic.start);
    throw new Error(`${diagnostic.file.fileName}:${line + 1}:${character + 1}: ${message}`);
  }
  const checker = program.getTypeChecker();
  const helper = program.getSourceFile(helperFile);
  if (!helper) throw new Error(`missing ${helperFile}`);
  const verified = verifyHelper(helper, checker);
  const inventory = { launches: 0, startup: 0 };
  for (const file of program.getSourceFiles()) inspectFile(file, checker, verified, inventory);
  return inventory;
}

function directCall(reference) {
  let node = reference;
  while (ts.isExpressionNode(node.parent) && unwrap(node.parent) === reference) node = node.parent;
  if (!ts.isCallExpression(node.parent) || node.parent.expression !== node || node.parent.questionDotToken) {
    fail(reference, "use direct calls for guarded child-process bindings");
  }
  return node.parent;
}

function checkModuleAccess(node, checker) {
  if (ts.isCallExpression(node) && node.arguments.some((arg) => childModules.has(literal(arg)))) {
    fail(node, "use a static import for guarded child-process bindings");
  }
  if (ts.isImportEqualsDeclaration(node) && ts.isExternalModuleReference(node.moduleReference) &&
      childModules.has(literal(node.moduleReference.expression))) fail(node, "use a static ES import for child processes");
  if (ts.isExportDeclaration(node) && childModules.has(literal(node.moduleSpecifier))) {
    fail(node, "child-process bindings must not be re-exported");
  }
  if (ts.isExportSpecifier(node) && !node.isTypeOnly && !node.parent.parent.isTypeOnly &&
      childModules.has(importBinding(checker.getExportSpecifierLocalTargetSymbol(node))?.module)) {
    fail(node, "child-process bindings must not be re-exported");
  }
}

function inspectFile(file, checker, verified, inventory) {
  const symbol = (node) => bindingSymbol(unwrap(node), checker);
  const binding = (node) => importBinding(symbol(node));
  const runner = file.fileName === runnerFile;
  let forwarded = 0;
  let parameterUses = 0;
  let wrapper;
  const helperCall = (call) => {
    const imported = binding(call.expression);
    if (!imported || !imported.module.startsWith(".")) return undefined;
    const path = posix.join(posix.dirname(file.fileName), imported.module);
    if (path !== helperFile && `${path}.ts` !== helperFile) return undefined;
    if (imported.name === "tripwireChildEnv") return tripwire;
    if (imported.name === "startupRejectingChildEnv") return startup;
  };
  const provenance = (node) => node && node !== unknown && readKey(node, guardKey, helperCall);
  walk(file, (node) => {
    if (runner && ts.isFunctionDeclaration(node) && node.name?.text === "startServer") {
      if (wrapper) fail(node, "expected one startServer declaration");
      wrapper = node;
    }
  });
  const firstParameter = wrapper?.parameters[0];
  if (wrapper && (!firstParameter || firstParameter.dotDotDotToken || !ts.isIdentifier(firstParameter.name))) {
    fail(wrapper, "startServer must have a named non-rest env parameter");
  }
  const parameter = firstParameter?.name;
  walk(file, (node) => {
    checkModuleAccess(node, checker);
    if (node !== verified.guard && dedicatedEnvReference(node)) {
      fail(node, "only the guard helper may access the dedicated tripwire environment key");
    }
    if (!ts.isIdentifier(node)) return;
    if (node !== parameter && isBinding(node, parameter, checker)) parameterUses++;
    if (wrapper && node !== wrapper.name && isBinding(node, wrapper.name, checker)) {
      const call = directCall(node);
      const guard = provenance(call.arguments[0]);
      if (guard === startup && inventory.startup === 0 && inScope(call, (parent) => {
        if (!ts.isCallExpression(parent) || literal(parent.arguments[0]) !== startupTitle) return false;
        const test = binding(parent.expression);
        return test?.module === "@playwright/test" && test.name === "test" &&
          inScope(call, (callback) => callback === parent.arguments[1]);
      })) {
        inventory.startup++;
      } else if (guard !== tripwire) {
        fail(call, "startServer effective env must retain the rejecting runtime");
      }
      return;
    }
    const imported = binding(node);
    if (!childModules.has(imported?.module) || node === imported.local) return;
    const access = node.parent;
    const namespace = !imported.name;
    const member = namespace && (ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) &&
      access.expression === node && !access.questionDotToken;
    const method = member ? memberName(access) : imported.name;
    if (!method || !childMethods.has(method)) fail(node, "use direct calls to supported child-process APIs");
    const call = directCall(member ? access : node);
    if (file.fileName === helperFile && method === "spawn" && call.arguments.length === 1) {
      const command = call.arguments[0];
      const assertion = literal(command) === fallback ? "assertRejectingCopilotCLI" :
        isBinding(command, verified.start.name, checker) ? "assertStartupRejectingCopilotCLI" : undefined;
      if (assertion && inScope(call, (parent) => parent === verified.functions.get(assertion))) return;
    }
    const env = optionsEnv(call, method);
    if (wrapper && inScope(call, (parent) => parent === wrapper)) {
      if (!env || env === unknown || !isBinding(env, parameter, checker)) {
        fail(call, "startServer must forward its env parameter to the child");
      }
      forwarded++;
    } else if (provenance(env) !== tripwire) {
      fail(call, `${method} effective env must retain the rejecting runtime`);
    }
    inventory.launches++;
  });
  if (wrapper && (forwarded !== 1 || parameterUses !== 1)) {
    fail(wrapper, "startServer must only forward its env parameter to one child process");
  }
}

module.exports = { checkRuntimeGuard, startupTitle };
