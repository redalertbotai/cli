function requireToken(req, res, next) {
  if (!req.get('authorization')) {
    return res.status(401).end();
  }
  return next();
}

module.exports = { requireToken };
