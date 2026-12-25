const express = require('express');
const { requireToken } = require('./middleware/requireToken');
const { ordersRouter } = require('./routes/orders');

const app = express();
app.use(requireToken);
app.use('/v1/orders', ordersRouter);
app.listen(8080);
