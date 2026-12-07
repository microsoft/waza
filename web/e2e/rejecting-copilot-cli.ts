import { spawn } from "node:child_process";
import { constants } from "node:fs";
import { access, stat } from "node:fs/promises";
import { isAbsolute } from "node:path";

const dedicatedPath = process.env.WAZA_E2E_REJECTING_COPILOT_CLI_PATH;

export const rejectingCopilotCLIPath = dedicatedPath ?? "/usr/bin/false";

// Only the dedicated startup-test server may run this rejector. The shared
// server keeps the CI tripwire above, which must never be launched.
export const startupRejectingCopilotCLIPath = "/usr/bin/false";

export function tripwireChildEnv(extra?: Record<string, string>): NodeJS.ProcessEnv {
  return {
    ...process.env,
    ...extra,
    COPILOT_CLI_PATH: rejectingCopilotCLIPath,
  };
}

export function startupRejectingChildEnv(extra?: Record<string, string>): NodeJS.ProcessEnv {
  return {
    ...process.env,
    ...extra,
    COPILOT_CLI_PATH: startupRejectingCopilotCLIPath,
  };
}

export async function assertRejectingCopilotCLI(): Promise<void> {
  if (dedicatedPath !== undefined) {
    if (!isAbsolute(dedicatedPath)) {
      throw new Error("WAZA_E2E_REJECTING_COPILOT_CLI_PATH must be absolute.");
    }
    const details = await stat(dedicatedPath);
    if (!details.isFile()) {
      throw new Error("WAZA_E2E_REJECTING_COPILOT_CLI_PATH must identify a regular file.");
    }
    await access(dedicatedPath, constants.X_OK);
    try {
      await access(`${dedicatedPath}.invoked`);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return;
      throw error;
    }
    throw new Error("The dedicated rejecting Copilot CLI guard was unexpectedly invoked.");
  }

  const exitCode = await new Promise<number | null>((resolve, reject) => {
    const fallback = spawn("/usr/bin/false");
    fallback.once("error", reject);
    fallback.once("exit", resolve);
  });
  if (exitCode !== 1) {
    throw new Error(`Standalone rejecting Copilot CLI fallback exited with ${exitCode}; expected 1.`);
  }
}

export async function assertStartupRejectingCopilotCLI(): Promise<void> {
  const exitCode = await new Promise<number | null>((resolve, reject) => {
    const startupRejector = spawn(startupRejectingCopilotCLIPath);
    startupRejector.once("error", reject);
    startupRejector.once("exit", resolve);
  });
  if (exitCode !== 1) {
    throw new Error(`Startup-rejecting Copilot CLI exited with ${exitCode}; expected 1.`);
  }
}
