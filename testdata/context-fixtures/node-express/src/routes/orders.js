const express = require('express');
const { listOrders } = require('../services/orderService');

const ordersRouter = express.Router();

ordersRouter.get('/', (req, res) => {
  res.json(listOrders());
});

module.exports = { ordersRouter };
