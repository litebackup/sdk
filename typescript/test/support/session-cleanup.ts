import { execFileSync, spawn } from "node:child_process";

interface Registration {
  pid?: number;
  arguments: string[];
}

/** Registers exact test sessions and stops their processes when the test exits. */
export class SessionCleanup {
  private readonly registrations: Registration[] = [];
  private stopping = false;
  private failure: Error | undefined;
  private readonly child;
  private readonly completion: Promise<void>;

  constructor(command = "python3", arguments_ = ["../testdata/stop_sessions.py"]) {
    this.child = spawn(command, arguments_, {
      detached: true,
      stdio: ["pipe", "ignore", "inherit"],
    });
    // Capture completion immediately, including spawn errors and early exits.
    // Resolve here so a failure before teardown cannot be an unhandled rejection.
    this.completion = new Promise((resolve) => {
      this.child.once("error", (error) => {
        this.failure = error;
      });
      this.child.once("close", (code, signal) => {
        if (code !== 0 || !this.stopping) this.failure = new Error(`session cleanup exited ${code ?? signal}`);
        resolve();
      });
    });
    this.child.stdin.on("error", (error: Error) => { this.failure = error; });
  }

  register(registration: Registration): void {
    this.registrations.push(registration);
    if (this.failure) throw this.failure;
    if (this.child.exitCode !== null || this.child.signalCode !== null) {
      this.failure = new Error("session cleanup exited before registration");
      throw this.failure;
    }
    this.child.stdin.write(`${JSON.stringify(registration)}\n`);
  }

  async stop(): Promise<void> {
    this.stopping = true;
    this.child.stdin.end();
    await this.completion;
    if (this.failure) {
      // An early failure must still stop every registered session and server.
      execFileSync("python3", ["../testdata/stop_sessions.py"], {
        input: this.registrations.map((registration) => JSON.stringify(registration)).join("\n") + "\n",
      });
      throw this.failure;
    }
  }
}
