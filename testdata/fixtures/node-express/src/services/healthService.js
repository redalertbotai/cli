const { loadStatus } = require("../repositories/healthRepo");
const { formatStatus } = require("../lib/format");

function checkHealth() {
  return { status: formatStatus("health", loadStatus()) };
}

module.exports = { checkHealth };
