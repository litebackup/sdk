/** The SDK version sent with every call. */
export const sdkVersion = "2.1.0-beta.1";

/** The oldest daemon this SDK talks to; connecting to an older one fails with daemon_unsupported. */
export const minimumDaemonVersion = "2.0.0";

/** Orders dotted numeric versions, ignoring any -suffix; unparsable parts count as zero. @internal */
export function compareVersions(left: string, right: string): number {
  const parts = (version: string) => version.split("-", 1)[0]!.split(".").map((part) => Number.parseInt(part, 10) || 0);
  const leftParts = parts(left);
  const rightParts = parts(right);
  for (let index = 0; index < Math.max(leftParts.length, rightParts.length); index++) {
    const difference = (leftParts[index] ?? 0) - (rightParts[index] ?? 0);
    if (difference !== 0) {
      return difference;
    }
  }
  return 0;
}
