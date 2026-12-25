from fastapi import Header, HTTPException


def require_token(authorization: str = Header(default="")):
    if not authorization:
        raise HTTPException(status_code=401)
