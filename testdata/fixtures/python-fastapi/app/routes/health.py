from fastapi import APIRouter

from app.common.utils import format_status
from app.services.health_service import check_health

router = APIRouter()


@router.get("/health/details")
def health_details() -> dict[str, str]:
    return check_health()


@router.get("/ready")
def ready() -> dict[str, str]:
    return {"status": format_status("ready", "ok")}
