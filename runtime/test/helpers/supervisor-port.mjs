export function readSupervisorPort(output) {
  for (const line of output.split("\n")) {
    let record;
    try { record = JSON.parse(line); } catch { continue; }
    if (record?.event === "supervisor_listening"
      && Number.isInteger(record.port) && record.port > 0 && record.port <= 65535) return record.port;
  }
}
