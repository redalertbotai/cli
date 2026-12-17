const express = require("express");
const { checkHealth } = require("../services/healthService");
const { formatStatus } = require("../lib/format");

const router = express.Router();

router.get("/health/details", (req, res) => res.json(checkHealth()));
router.get("/ready", (req, res) => res.json({ status: formatStatus("ready", "ok") }));

module.exports = router;
