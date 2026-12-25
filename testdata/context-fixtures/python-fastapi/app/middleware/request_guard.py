from fastapi import FastAPI, Request


def install_request_guard(app: FastAPI) -> None:
    @app.middleware("http")
    async def guard(request: Request, call_next):
        return await call_next(request)
