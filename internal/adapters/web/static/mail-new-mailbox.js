// Address chips for the New mailbox form. Without this script the field is a
// plain text input that is submitted as typed.
(function () {
    var input = document.getElementById("mail-addr-input");
    var chips = document.getElementById("mail-chips");
    if (!input || !chips) return;

    function removeChip(chip) {
        chip.remove();
        input.focus();
    }

    function wire(chip) {
        var x = chip.querySelector("button");
        if (x) x.addEventListener("click", function () { removeChip(chip); });
    }

    function add(text) {
        text = text.trim();
        if (!text) return;
        var have = chips.querySelectorAll('input[name="address"]');
        for (var i = 0; i < have.length; i++) if (have[i].value === text) return;
        var chip = document.createElement("span");
        chip.className = "mail-chip mono";
        var hidden = document.createElement("input");
        hidden.type = "hidden";
        hidden.name = "address";
        hidden.value = text;
        var x = document.createElement("button");
        x.type = "button";
        x.className = "mail-chip-x";
        x.setAttribute("aria-label", "Remove " + text);
        x.textContent = "✕";
        chip.appendChild(hidden);
        chip.appendChild(document.createTextNode(text));
        chip.appendChild(x);
        chips.appendChild(chip);
        wire(chip);
    }

    Array.prototype.forEach.call(chips.querySelectorAll(".mail-chip"), wire);

    input.addEventListener("keydown", function (e) {
        if (e.key === "Enter" || e.key === ",") {
            e.preventDefault();
            add(input.value);
            input.value = "";
        } else if (e.key === "Backspace" && input.value === "") {
            var last = chips.lastElementChild;
            if (last) last.remove();
        }
    });
    input.addEventListener("paste", function (e) {
        var t = (e.clipboardData || window.clipboardData).getData("text");
        if (/[,\s]/.test(t.trim())) {
            e.preventDefault();
            t.split(/[,\s]+/).forEach(add);
        }
    });
    input.form.addEventListener("submit", function () {
        add(input.value);
        input.value = "";
    });
})();
