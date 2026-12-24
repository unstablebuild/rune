class Shape:
    """Shape is implemented by every figure."""

    def area(self) -> float:
        raise NotImplementedError


class Square(Shape):
    """Square is a Shape with four equal sides."""

    def __init__(self, side: float) -> None:
        self.side = side

    def area(self) -> float:
        return self.side * self.side