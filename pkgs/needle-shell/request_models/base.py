"""Base class for all tool requests."""
from __future__ import annotations
from pydantic import BaseModel, Field


class BaseRequest(BaseModel):
    """All tool requests inherit from this.  Validates fields before execution."""
    pass
