from fastapi import APIRouter, Depends

from app.deps.auth import require_token
from app.services.order_service import list_orders

router = APIRouter(prefix="/v1/orders")


@router.get("/", dependencies=[Depends(require_token)])
def orders():
    return list_orders()
